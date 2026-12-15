"""Check the annotated API and exercise generated cases against a disposable server."""

import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
from urllib.request import Request, urlopen

import yaml


def check_annotations(spec_path, swagger_path):
    spec = yaml.safe_load(spec_path.read_text())
    declared = spec["paths"]
    swagger = json.loads(swagger_path.read_text())
    generated = swagger["paths"]
    schemes = swagger.get("securityDefinitions", {})
    for path, methods in declared.items():
        for method, operation in methods.items():
            annotated = generated[path][method]
            where = (method, path)
            assert operation["operationId"] == annotated["operationId"], where
            assert set(operation["responses"]) == set(annotated["responses"]), where
            expected = {name.casefold() for entry in operation.get("security", []) for name in entry}
            actual = {name.casefold() for entry in annotated.get("security", []) for name in entry}
            assert expected == actual, where
            for entry in annotated.get("security", []):
                for name in entry:
                    scheme = schemes[name]
                    assert (scheme["type"], scheme["in"], scheme["name"]) == (
                        "apiKey", "header", "Authorization"
                    ), where
            if operation["operationId"] == "listOwnServices":
                spec_ref = operation["responses"]["200"]["content"]["application/json"]["schema"]["$ref"]
                spec_schemas = spec["components"]["schemas"]
                spec_page = spec_schemas[spec_ref.removeprefix("#/components/schemas/")]
                options = spec_page["properties"]["next_after"]["oneOf"]
                cursor_shapes = set()
                for option in options:
                    if "$ref" in option:
                        option = spec_schemas[option["$ref"].removeprefix("#/components/schemas/")]
                    cursor_shapes.add((option["type"], option.get("format")))
                swagger_ref = annotated["responses"]["200"]["schema"]["$ref"]
                swagger_page = swagger["definitions"][swagger_ref.removeprefix("#/definitions/")]
                cursor = swagger_page["properties"]["next_after"]
                assert cursor_shapes == {("string", "uuid"), ("null", None)}, (where, cursor_shapes)
                assert (cursor["type"], cursor.get("format")) == ("string", "uuid") and (
                    cursor.get("x-nullable") is True
                ), (where, "next_after must be a nullable UUID", cursor)
    print("Operation IDs, response statuses, bearer security and provider cursor match the OpenAPI contract.")


def request(host, path, payload=None, *, method=None, token=None, expected_status=None):
    body = json.dumps(payload).encode() if payload is not None else None
    headers = {"Content-Type": "application/json"}
    if token is not None:
        headers["Authorization"] = f"Bearer {token}"
    with urlopen(Request(host + path, data=body, headers=headers, method=method), timeout=2) as response:
        if expected_status is not None and response.status != expected_status:
            raise RuntimeError(f"{method} {path}: expected HTTP {expected_status}, got {response.status}")
        return json.load(response)


def run_generated(spec_path, config, host, directory, token, tag_filter):
    subprocess.run(
        ["schemathesis", "--config-file", str(config), "run", str(spec_path), "--url", host,
         "--checks", "all", "--generation-database", "none", "--max-examples", "8",
         "--seed", "14511", "--header", f"Authorization: Bearer {token}", "--no-color",
         "--continue-on-failure", tag_filter, "ProviderServices"],
        cwd=directory, check=True, timeout=180,
    )


def check_generated_contract(spec_path, binary, config):
    host = "http://127.0.0.1:8080"
    with tempfile.TemporaryDirectory(prefix="youmeet-openapi-") as directory:
        env = dict(os.environ, GIN_MODE="release", DB_TYPE="sqlite", DB_PATH=str(Path(directory) / "api.db"))
        with subprocess.Popen([binary], cwd=directory, env=env) as api:
            try:
                for _ in range(60):
                    if api.poll() is not None:
                        raise RuntimeError(f"Contract API exited during startup ({api.returncode})")
                    try:
                        if request(host, "/health-check/readiness") == {"status": "ready"}:
                            break
                    except OSError:
                        pass
                    time.sleep(0.2)
                else:
                    raise RuntimeError("Contract API failed readiness")

                account = {"email": "contract@example.test", "password": "disposable-contract-fixture"}
                request(host, "/auth/register", dict(account, role="client", name="Contract fixture"))
                token = request(host, "/auth/login", account)["token"]
                run_generated(spec_path, config, host, directory, token, "--exclude-tag")

                provider = dict(account, email="provider-contract@example.test")
                request(host, "/auth/register", dict(provider, role="professional", name="Contract provider"))
                token = request(host, "/auth/login", provider)["token"]
                path = "/professionals/me/services"
                details = {"name": "Consultation", "description": "", "price": 0}
                created = request(host, path, dict(details, duration_minutes=30),
                                  method="POST", token=token, expected_status=201)
                listed = request(host, path, method="GET", token=token, expected_status=200)
                assert listed == {"items": [created], "next_after": None}, "Created service is missing from its owner's list"
                replacement = dict(details, name="Updated consultation")
                updated = request(host, f"{path}/{created['id']}/details", replacement,
                                  method="PUT", token=token, expected_status=200)
                assert updated == dict(created, **replacement), "Replacement did not preserve service identity and duration"
                run_generated(spec_path, config, host, directory, token, "--include-tag")
            finally:
                if api.poll() is None:
                    api.terminate()
                    try:
                        api.wait(timeout=35)
                    except subprocess.TimeoutExpired:
                        api.kill()
                        api.wait()


if __name__ == "__main__":
    root = Path(__file__).resolve().parents[2]
    spec = root / "api-spec.yaml"
    check_annotations(spec, Path(sys.argv[1]))
    check_generated_contract(spec, Path(sys.argv[2]).resolve(), root / ".github/ci/schemathesis.toml")
