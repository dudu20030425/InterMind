#!/usr/bin/env python3
"""Portable local launcher. No credentials, data or external project paths in Git."""
from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
STATE = ROOT / "runtime" / "local"
BACKEND = ROOT / "backend"
FRONTEND = ROOT / "frontend"
MODEL = "nomic-embed-text:v1.5"
PROJECT = "intermind-" + hashlib.sha256(str(ROOT).encode()).hexdigest()[:10]
MIGRATIONS = (
    "20261128_optimization01_state_v1.up.sql",
    "optimization01_stage58_verification.sql",
    "optimization02_project_v1.up.sql",
    "optimization02_project_topics_v1.up.sql",
    "optimization02_interview_plans_v1.up.sql",
    "optimization02_question_bases_v1.up.sql",
)
TABLES = (
    "user", "user_model", "interview_record", "interview_dialogues",
    "interview_evaluation", "answer_report", "resume", "prediction_record",
    "prediction_question", "interview_state_sessions", "interview_question_publications",
    "interview_assessment_runs", "interview_state_events", "interview_verification_details",
    "opt2_projects", "opt2_project_versions", "opt2_project_files", "opt2_symbols",
    "opt2_occurrences", "opt2_chunks", "opt2_import_jobs", "opt2_project_topics",
    "opt2_interview_plans", "opt2_question_bases",
)
PORTS = (13024, 28895)
HTTP = urllib.request.build_opener(urllib.request.ProxyHandler({}))

def check_command(name: str) -> str:
    path = shutil.which(name)
    if not path:
        raise RuntimeError(f"Missing prerequisite: {name}. See README.md.")
    return path

def run(args, *, cwd=ROOT, env=None, capture=False):
    return subprocess.run(
        [str(a) for a in args], cwd=cwd, env=env, check=True,
        text=True, stdout=subprocess.PIPE if capture else None,
    ).stdout

def write_private(path: Path, content: str):
    # Create with owner-only POSIX permissions; Windows users must protect account ACLs.
    path.parent.mkdir(parents=True, exist_ok=True)
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8", newline="\n") as f:
        f.write(content)

def bootstrap_sql() -> str:
    base = (BACKEND / "deploy" / "init.sql").read_text(encoding="utf-8-sig")
    base = re.sub(r"(?im)^\s*CREATE\s+DATABASE\b[^\r\n]*", "", base)
    base = re.sub(r"(?im)^\s*USE\s+`?interview_agent`?\s*;", "", base)
    return "USE `intermind`;\n" + base + "\n" + "\n".join(
        (ROOT / "migrations" / p).read_text(encoding="utf-8-sig") for p in MIGRATIONS
    )

def compose(*args, capture=False):
    return run(["docker", "compose", "--project-name", PROJECT, "--env-file",
                STATE / "compose.env", "-f", ROOT / "compose.yaml", *args], capture=capture)

def initialization():
    STATE.mkdir(parents=True, exist_ok=True, mode=0o700)
    secret_path = STATE / "secrets.json"
    if secret_path.exists():
        sec = json.loads(secret_path.read_text())
    else:
        # Never regenerate secrets over existing persistent state.
        if any(STATE.iterdir()):
            raise RuntimeError("Incomplete local state; preserve it and inspect before retrying.")
        sec = {k: secrets.token_hex(32) for k in (
            "mysql_root_password", "mysql_app_password", "redis_password",
            "milvus_root_password", "milvus_app_password", "minio_password", "jwt_secret"
        )}
        sec["user_model_api_key_secret"] = secrets.token_hex(16)
        write_private(secret_path, json.dumps(sec, indent=2) + "\n")
    config_env = {
        "IM_MYSQL_ROOT": sec["mysql_root_password"],
        "IM_MYSQL_APP": sec["mysql_app_password"],
        "IM_REDIS_PASSWORD": sec["redis_password"],
        "IM_MINIO_PASSWORD": sec["minio_password"],
    }
    write_private(STATE / "compose.env", "".join(f"{k}={v}\n" for k, v in config_env.items()))
    # Use the documented v2.5 Milvus user.yaml override. Only local gRPC is exposed.
    write_private(STATE / "milvus-user.yaml",
        "common:\n  security:\n    authorizationEnabled: true\n"
        f'    defaultRootPassword: "{sec["milvus_root_password"]}"\n'
        f'minio:\n  accessKeyID: "intermind"\n  secretAccessKey: "{sec["minio_password"]}"\n')
    write_private(STATE / "bootstrap.sql", bootstrap_sql())
    return sec

def database_ready() -> str:
    tables = ",".join("'" + t + "'" for t in TABLES)
    sql = (
        "SELECT DATABASE();"
        f"SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='intermind' AND table_type='BASE TABLE' AND table_name IN ({tables});"
        "SELECT @@server_uuid;"
    )
    command = 'MYSQL_PWD="$MYSQL_PASSWORD" mysql --batch --skip-column-names -h 127.0.0.1 -u "$MYSQL_USER" "$MYSQL_DATABASE" -e "$1"'
    lines = compose("exec", "-T", "mysql", "sh", "-c", command, "sh", sql, capture=True).splitlines()
    if len(lines) != 3 or lines[0] != "intermind" or lines[1] != str(len(TABLES)) or not re.fullmatch("[a-fA-F0-9-]{36}", lines[2]):
        raise RuntimeError("Database schema verification failed; no application was started.")
    return lines[2]

def ollama_model() -> str:
    pin = STATE / "embedding.digest"
    if not pin.exists():
        compose("exec", "-T", "ollama", "ollama", "pull", MODEL)
    with HTTP.open("http://127.0.0.1:21434/api/tags", timeout=15) as res:
        models = [m for m in json.load(res)["models"] if m.get("model") == MODEL]
    if len(models) != 1:
        raise RuntimeError("Required local embedding model is unavailable.")
    model = models[0]
    digest = model["digest"]
    if not re.fullmatch("[0-9a-f]{64}", digest) or model.get("details", {}).get("format") != "gguf":
        raise RuntimeError("Invalid local embedding model identity.")
    if pin.exists() and pin.read_text().strip() != digest:
        raise RuntimeError("Embedding model changed; do not reuse an index built with another digest.")
    write_private(pin, digest + "\n")
    return digest

def app_config(digest: str) -> Path:
    template = (ROOT / "config" / "config.template.yaml").read_text(encoding="utf-8")
    template = re.sub(r'(?m)^(\s*embedding_digest:\s*)"[^"]+"', r'\g<1>"' + digest + '"', template)
    # Host processes connect to Docker's explicit IPv4 loopback port.
    template = template.replace("[::1]:29530", "127.0.0.1:29530")
    path = STATE / "config.yaml"
    write_private(path, template)
    return path

def app_environment(sec, uuid, config):
    env = os.environ.copy()
    env.update({
        "INTERMIND_CONFIG_PATH": str(config),
        "PWD": str(BACKEND),
        "MIANSHI_OPT1_MODE": "core",
        "MIANSHI_OPT1_DB_SERVER_UUID": uuid,
        "USER_MODEL_API_KEY_SECRET": sec["user_model_api_key_secret"],
        "OPT123_PRIVATE_MILVUS_PASSWORD": sec["milvus_app_password"],
        "INTERMIND_DB_PASSWORD": sec["mysql_app_password"],
        "INTERMIND_REDIS_PASSWORD": sec["redis_password"],
        "INTERMIND_JWT_SECRET": sec["jwt_secret"],
    })
    return env

def frontend_environment():
    env = os.environ.copy()
    env.update(NEXT_PUBLIC_API_BASE_URL="/api", INTERNAL_API_URL="http://127.0.0.1:28895")
    return env

def port_open(port):
    with socket.socket() as s:
        s.settimeout(0.25)
        return s.connect_ex(("127.0.0.1", port)) == 0

def http_status(url):
    try:
        with HTTP.open(url, timeout=2) as res:
            return res.status
    except urllib.error.HTTPError as err:
        return err.code
    except (OSError, urllib.error.URLError):
        return 0

def wait_http(process, url, acceptable, timeout=90):
    until = time.monotonic() + timeout
    while time.monotonic() < until and process.poll() is None:
        if http_status(url) in acceptable:
            return
        time.sleep(1)
    raise RuntimeError(f"Service did not become ready: {url}; consult runtime/local logs.")

def stop_children(processes):
    for p in reversed(processes):
        if p.poll() is None:
            p.terminate()
            try:
                p.wait(timeout=15)
            except subprocess.TimeoutExpired:
                p.kill()
                p.wait()

def start():
    for name in ("docker", "go", "node", "pdftotext"):
        check_command(name)
    npm = check_command("npm.cmd" if os.name == "nt" else "npm")
    compose_version = run(["docker", "compose", "version"], capture=True).strip()
    print(compose_version)
    if any(port_open(p) for p in PORTS):
        raise RuntimeError("Application port 13024 or 28895 already in use; refusing to replace it.")
    if (BACKEND / ".env").exists() or (BACKEND / "config.yaml").exists():
        raise RuntimeError("Existing manual backend configuration detected. Use a fresh clone for this launcher.")
    sec = initialization()
    # Compose owns only this checkout's named volumes. Conflicting ports cause
    # Docker to fail; the launcher does not terminate another application's processes.
    compose("up", "-d", "--wait", "--wait-timeout", "420")
    uuid = database_ready()
    config = app_config(ollama_model())
    env = app_environment(sec, uuid, config)
    suffix = ".exe" if os.name == "nt" else ""
    backend_exe = STATE / ("intermind-backend" + suffix)
    provision_exe = STATE / ("intermind-milvus-provision" + suffix)
    run(["go", "build", "-trimpath", "-o", backend_exe, "."], cwd=BACKEND)
    run(["go", "build", "-trimpath", "-o", provision_exe, "./cmd/intermindmilvusprovision"], cwd=BACKEND)
    run([provision_exe, "--config", config, "--root-secrets", STATE / "secrets.json",
         "--app-secrets", STATE / "secrets.json", "--role", "intermind_private_role"], cwd=BACKEND)
    fenv = frontend_environment()
    run([npm, "ci"], cwd=FRONTEND, env=fenv)
    run([npm, "run", "build"], cwd=FRONTEND, env=fenv)
    processes = []
    with (STATE / "backend.log").open("ab") as blog, (STATE / "frontend.log").open("ab") as flog:
        try:
            b = subprocess.Popen([str(backend_exe)], cwd=BACKEND, env=env, stdout=blog, stderr=subprocess.STDOUT)
            processes.append(b)
            wait_http(b, "http://127.0.0.1:28895/api/projects", {401})
            next_cli = FRONTEND / "node_modules" / "next" / "dist" / "bin" / "next"
            f = subprocess.Popen(["node", str(next_cli), "start", "-H", "127.0.0.1", "-p", "13024"],
                                 cwd=FRONTEND, env=fenv, stdout=flog, stderr=subprocess.STDOUT)
            processes.append(f)
            wait_http(f, "http://127.0.0.1:13024/login", {200})
            wait_http(f, "http://127.0.0.1:13024/api/projects", {401})
            print("InterMind ready: http://127.0.0.1:13024/login (Ctrl+C stops app processes)", flush=True)
            while all(p.poll() is None for p in processes):
                time.sleep(1)
            raise RuntimeError("An application process exited. See runtime/local logs.")
        finally:
            stop_children(processes)

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("start", "status", "stop"))
    args = parser.parse_args()
    if args.action == "start":
        start()
    elif args.action == "status":
        if (STATE / "compose.env").exists():
            compose("ps")
        print("Login HTTP:", http_status("http://127.0.0.1:13024/login"))
        print("Backend API HTTP:", http_status("http://127.0.0.1:28895/api/projects"))
    else:
        if any(port_open(p) for p in PORTS):
            raise RuntimeError("Stop the foreground launcher with Ctrl+C first.")
        if (STATE / "compose.env").exists():
            compose("down")  # deliberately keep volumes

if __name__ == "__main__":
    try:
        main()
    except KeyboardInterrupt:
        print("\nStopped application processes. Use 'stop' to stop infrastructure; data is preserved.")
    except (RuntimeError, OSError, subprocess.CalledProcessError) as exc:
        print(f"InterMind: {exc}", file=sys.stderr)
        sys.exit(1)
