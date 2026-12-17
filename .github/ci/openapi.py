"""Check the annotated API and exercise generated cases against a disposable server."""

from collections.abc import Iterator
from contextlib import contextmanager
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
from urllib.error import HTTPError
from urllib.request import Request, urlopen

import yaml


AVAILABILITY_PATH = "/professionals/me/availability"
AVAILABILITY_FLAG = "YOUMEET_LIVE_AVAILABILITY_EDITS"
AVAILABILITY_SCHEMAS = ("WeeklyAvailability", "WeeklyAvailabilityWindow", "ScheduleRevisionConflict")
# Swag 1.16 cannot emit these keywords from Go type annotations.
SWAG_UNSUPPORTED = ("additionalProperties", "maxItems", "pattern")


def swagger_availability_schema(schema: dict[str, object], schemas: dict[str, dict[str, object]]) -> dict[str, object]:
    """Translate the availability schema subset to Swagger 2.0."""
    if "$ref" in schema:
        name = schema["$ref"].removeprefix("#/components/schemas/")
        if name == "UUID":
            return swagger_availability_schema(schemas[name], schemas)
        assert name in AVAILABILITY_SCHEMAS, name
        return {"$ref": f"#/definitions/provider_handler.{name}"}
    result = {key: value for key, value in schema.items() if key != "description"}
    if "const" in result:
        result["enum"] = [result.pop("const")]
    if "properties" in result:
        result["properties"] = {
            key: swagger_availability_schema(value, schemas) for key, value in result["properties"].items()
        }
    if "items" in result:
        result["items"] = swagger_availability_schema(result["items"], schemas)
    if "required" in result:
        result["required"] = sorted(result["required"])
    return result


def complete_availability_schema(generated: dict[str, object], expected: dict[str, object]) -> None:
    # Keep Swag's actual fields and references so the parity check still detects annotation drift.
    for key in SWAG_UNSUPPORTED:
        if key in expected:
            generated.setdefault(key, expected[key])
    if "required" in generated:
        generated["required"].sort()
    for key, child in generated.get("properties", {}).items():
        if key in expected.get("properties", {}):
            complete_availability_schema(child, expected["properties"][key])
    if "items" in generated and "items" in expected:
        complete_availability_schema(generated["items"], expected["items"])


def prepare_availability_swagger(spec_path: Path, swagger_path: Path) -> None:
    spec = yaml.safe_load(spec_path.read_text())
    schemas = spec["components"]["schemas"]
    swagger = json.loads(swagger_path.read_text())
    for key in ("title", "version"):
        swagger["info"].setdefault(key, spec["info"][key])
    for name in AVAILABILITY_SCHEMAS:
        expected = swagger_availability_schema(schemas[name], schemas)
        complete_availability_schema(swagger["definitions"][f"provider_handler.{name}"], expected)
    swagger_path.write_text(json.dumps(swagger, indent=2) + "\n")


def check_availability_annotations(spec: dict[str, object], swagger: dict[str, object]) -> None:
    schemas = spec["components"]["schemas"]
    expected_routes = spec["paths"][AVAILABILITY_PATH]
    generated_routes = swagger["paths"][AVAILABILITY_PATH]
    expected_body = expected_routes["put"]["requestBody"]
    actual_bodies = [param for param in generated_routes["put"].get("parameters", []) if param["in"] == "body"]
    assert len(actual_bodies) == 1 and actual_bodies[0].get("required") == expected_body["required"], AVAILABILITY_PATH
    assert actual_bodies[0]["schema"] == swagger_availability_schema(
        expected_body["content"]["application/json"]["schema"], schemas,
    ), (AVAILABILITY_PATH, "put body")
    for method, status in (("get", "200"), ("put", "200"), ("put", "409")):
        expected = expected_routes[method]["responses"][status]["content"]["application/json"]["schema"]
        assert generated_routes[method]["responses"][status]["schema"] == swagger_availability_schema(
            expected, schemas,
        ), (AVAILABILITY_PATH, method, status)
    for name in AVAILABILITY_SCHEMAS:
        generated = swagger["definitions"][f"provider_handler.{name}"]
        expected = swagger_availability_schema(schemas[name], schemas)
        assert generated == expected, (name, expected, generated)


def check_annotations(spec_path, swagger_path):
    spec = yaml.safe_load(spec_path.read_text())
    declared = spec["paths"]
    swagger = json.loads(swagger_path.read_text())
    for key in ("title", "version"):
        assert swagger["info"][key] == spec["info"][key], ("info", key)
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
    check_availability_annotations(spec, swagger)
    print("Operation IDs, response statuses, bearer security, provider cursor and availability schemas match OpenAPI.")


def request(host, path, payload=None, *, method=None, token=None, expected_status=None):
    body = json.dumps(payload).encode() if payload is not None else None
    headers = {"Content-Type": "application/json"}
    if token is not None:
        headers["Authorization"] = f"Bearer {token}"
    try:
        result = urlopen(Request(host + path, data=body, headers=headers, method=method), timeout=2)
    except HTTPError as error:
        if error.code != expected_status:
            raise
        result = error
    with result as response:
        if expected_status is not None and response.status != expected_status:
            raise RuntimeError(f"{method} {path}: expected HTTP {expected_status}, got {response.status}")
        return json.load(response)


def run_generated(spec_path, config, host, directory, token, *tag_filters):
    subprocess.run(
        ["schemathesis", "--config-file", str(config), "run", str(spec_path), "--url", host,
         "--checks", "all", "--generation-database", "none", "--max-examples", "8",
         "--seed", "14511", "--header", f"Authorization: Bearer {token}", "--no-color",
         "--continue-on-failure", *tag_filters],
        cwd=directory, check=True, timeout=180,
    )


@contextmanager
def contract_server(binary: str, flag: str | None) -> Iterator[tuple[str, str]]:
    host = "http://127.0.0.1:8080"
    with tempfile.TemporaryDirectory(prefix="youmeet-openapi-") as directory:
        env = dict(os.environ, GIN_MODE="release", DB_TYPE="sqlite", DB_PATH=str(Path(directory) / "api.db"))
        if flag is None:
            env.pop(AVAILABILITY_FLAG, None)
        else:
            env[AVAILABILITY_FLAG] = flag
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
                yield host, directory
            finally:
                if api.poll() is None:
                    api.terminate()
                    try:
                        api.wait(timeout=35)
                    except subprocess.TimeoutExpired:
                        api.kill()
                        api.wait()


def check_disabled_contract(binary: str) -> None:
    for flag in (None, "false"):
        label = flag or "unset"
        with contract_server(binary, flag) as (host, _):
            account = {"email": f"availability-disabled-{label}@example.test",
                       "password": "disposable-contract-fixture"}
            request(host, "/auth/register", dict(account, role="professional", name="Availability provider"),
                    expected_status=201)
            token = request(host, "/auth/login", account, expected_status=200)["token"]
            headers = {"Authorization": f"Bearer {token}", "Content-Type": "application/json"}
            for method, payload in (("GET", None), ("PUT", b'{"revision":"0","windows":[]}')):
                req = Request(host + AVAILABILITY_PATH, data=payload, headers=headers, method=method)
                try:
                    with urlopen(req, timeout=2) as response:
                        status = response.status
                except HTTPError as error:
                    with error:
                        status = error.code
                if status != 404:
                    raise RuntimeError(f"{method} {AVAILABILITY_PATH} with flag {label}: "
                                       f"expected HTTP 404, got {status}")
        print(f"Compiled API with availability flag {label}: authenticated GET and PUT return 404.")


def check_generated_contract(spec_path: Path, binary: str, config: Path) -> None:
    check_disabled_contract(binary)
    with contract_server(binary, "true") as (host, directory):
        account = {"email": "contract@example.test", "password": "disposable-contract-fixture"}
        request(host, "/auth/register", dict(account, role="client", name="Contract fixture"))
        token = request(host, "/auth/login", account)["token"]
        run_generated(spec_path, config, host, directory, token,
                      "--exclude-tag", "ProviderServices", "--exclude-tag", "ProviderAvailability")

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
        run_generated(spec_path, config, host, directory, token, "--include-tag", "ProviderServices")

        editor = dict(account, email="availability-contract@example.test")
        request(host, "/auth/register", dict(editor, role="professional", name="Availability provider"))
        token = request(host, "/auth/login", editor)["token"]
        path = AVAILABILITY_PATH
        initial = request(host, path, method="GET", token=token, expected_status=200)
        assert initial == {"revision": "0", "windows": []}, initial
        windows = [{"day_of_week": "monday", "start_time": "09:10", "end_time": "11:00"}]
        edit = dict(initial, windows=windows)
        committed = request(host, path, edit, method="PUT", token=token, expected_status=200)
        assert committed["revision"] != initial["revision"] and committed["windows"] == windows, committed
        stale = request(host, path, edit, method="PUT", token=token, expected_status=409)
        assert stale["error"] == "schedule_revision_conflict", stale
        assert request(host, path, method="GET", token=token, expected_status=200) == committed
        run_generated(spec_path, config, host, directory, token, "--include-tag", "ProviderAvailability")


if __name__ == "__main__":
    root = Path(__file__).resolve().parents[2]
    spec = root / "api-spec.yaml"
    swagger = Path(sys.argv[1])
    prepare_availability_swagger(spec, swagger)
    check_annotations(spec, swagger)
    check_generated_contract(spec, Path(sys.argv[2]).resolve(), root / ".github/ci/schemathesis.toml")
