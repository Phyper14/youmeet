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
    declared = yaml.safe_load(spec_path.read_text())["paths"]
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
    print("Operation IDs, response statuses and bearer security match the OpenAPI contract.")


def request(host, path, payload=None):
    body = json.dumps(payload).encode() if payload is not None else None
    headers = {"Content-Type": "application/json"}
    with urlopen(Request(host + path, data=body, headers=headers), timeout=2) as response:
        return json.load(response)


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
                subprocess.run(
                    ["schemathesis", "--config-file", str(config), "run", str(spec_path), "--url", host,
                     "--checks", "all", "--generation-database", "none", "--max-examples", "8",
                     "--seed", "14511", "--header", f"Authorization: Bearer {token}", "--no-color",
                     "--continue-on-failure"],
                    cwd=directory, check=True, timeout=180,
                )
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
