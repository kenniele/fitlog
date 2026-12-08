# /// script
# requires-python = ">=3.10"
# dependencies = ["PyJWT[crypto]>=2.10.1,<3"]
# ///
"""Provision one FitLog user's ChatGPT plan through the local system browser."""

import argparse
import base64
import datetime as dt
import fcntl
import hashlib
import json
import os
from pathlib import Path
import secrets
import stat
import tempfile
import time
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import parse_qs, urlencode, urlsplit
from urllib.request import Request, urlopen
import uuid
import webbrowser

import jwt

ISSUER = "https://auth.openai.com"
RESOURCE = "https://api.openai.com/v1"
INITIAL_CLIENT = "dynamic_agent_client"
PLAN_SCOPES = {"offline_access", "resource.invoke", "chatgpt.tokens.use.direct"}


def atomic_json(path, data):
    with tempfile.NamedTemporaryFile(mode="w", dir=path.parent, delete=False) as file:
        temporary = Path(file.name)
        try:
            json.dump(data, file)
            file.flush()
            os.fsync(file.fileno())
            file.close()
            os.replace(temporary, path)
        finally:
            temporary.unlink(missing_ok=True)


def private_json(path):
    if not path.exists():
        return {}
    if not path.is_file() or path.stat().st_mode & 0o077:
        raise ValueError(f"{path.name} requires mode 0600")
    return json.loads(path.read_text())


def callback_server(state, result):
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass  # The callback URL contains a one-time authorization code.

        def do_GET(self):
            location = urlsplit(self.path)
            query = parse_qs(location.query)
            if location.path != "/auth/callback":
                self.send_error(404)
                return
            if len(query.get("state", [])) != 1 or not secrets.compare_digest(
                query["state"][0], state
            ):
                self.send_error(400)
                return
            result.update({k: v[0] for k, v in query.items() if len(v) == 1})
            self.send_response(200)
            self.send_header("Content-Type", "text/plain; charset=utf-8")
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            self.wfile.write(
                "Вернись в терминал FitLog для результата подключения.".encode()
            )

    return HTTPServer(("127.0.0.1", 0), Handler)


def authorize(registration, previous, request_consent=False):
    state, nonce, verifier = (secrets.token_urlsafe(48) for _ in range(3))
    challenge = (
        base64.urlsafe_b64encode(hashlib.sha256(verifier.encode()).digest())
        .decode()
        .rstrip("=")
    )
    callback = {}
    with callback_server(state, callback) as server:
        redirect = f"http://127.0.0.1:{server.server_port}/auth/callback"
        params = dict(
            client_id=registration.get("client_id", INITIAL_CLIENT),
            ext_agent_host_id=registration["host_id"],
            state=state,
            nonce=nonce,
            response_type="code",
            scope="openid email profile " + " ".join(sorted(PLAN_SCOPES)),
            redirect_uri=redirect,
            resource=RESOURCE,
            code_challenge_method="S256",
            code_challenge=challenge,
        )
        if request_consent:
            params["prompt"] = "consent"
        if params["client_id"] == INITIAL_CLIENT:
            params["agent_name_hint"] = "FitLog"
        elif previous.get("id_token"):
            params["id_token_hint"] = previous["id_token"]
        if not webbrowser.open(f"{ISSUER}/api/accounts/authorize?{urlencode(params)}"):
            raise RuntimeError("Run sign-in on a computer with a system browser")
        deadline = time.monotonic() + 300
        server.timeout = 1
        while not callback and time.monotonic() < deadline:
            server.handle_request()
    if callback.get("error") or not callback.get("code"):
        raise ValueError("Sign-in was declined or expired")
    issued = callback.get("client_id") or registration.get("client_id")
    if (
        not issued
        or issued == INITIAL_CLIENT
        or issued != registration.get("client_id", issued)
    ):
        raise ValueError("Unexpected client registration returned")
    return (
        issued,
        nonce,
        dict(
            grant_type="authorization_code",
            client_id=issued,
            code=callback["code"],
            code_verifier=verifier,
            redirect_uri=redirect,
            resource=RESOURCE,
        ),
    )


def exchange(form, nonce, subject):
    request = Request(
        f"{ISSUER}/api/accounts/oauth/token", data=urlencode(form).encode()
    )
    with urlopen(request, timeout=30) as response:
        tokens = json.load(response)
    id_token = tokens["id_token"]
    keys = jwt.PyJWKClient(f"{ISSUER}/.well-known/jwks.json", timeout=10)
    claims = jwt.decode(
        id_token,
        keys.get_signing_key_from_jwt(id_token).key,
        algorithms=["RS256"],
        issuer=ISSUER,
        audience=form["client_id"],
        options={"require": ["exp", "sub", "iat", "nonce"]},
    )
    if (
        claims["nonce"] != nonce
        or not claims["sub"]
        or (subject and claims["sub"] != subject)
    ):
        raise ValueError("OAuth identity did not match the selected registration")
    if claims.get("azp", form["client_id"]) != form["client_id"]:
        raise ValueError("Unexpected authorized party")
    scopes = tokens["scope"].split()
    if not PLAN_SCOPES.issubset(scopes):
        # Remember the verified registration while disabling inference until the owner opts in.
        return dict(client_id=form["client_id"], subject=claims["sub"], scopes=scopes)
    if tokens["token_type"].lower() != "bearer":
        raise ValueError("Invalid token type")
    if (
        not tokens["access_token"]
        or not tokens["refresh_token"]
        or tokens["expires_in"] <= 0
    ):
        raise ValueError("Incomplete renewable session")
    expiry = dt.datetime.now(dt.timezone.utc) + dt.timedelta(
        seconds=tokens["expires_in"]
    )
    return dict(
        client_id=form["client_id"],
        subject=claims["sub"],
        id_token=id_token,
        access_token=tokens["access_token"],
        refresh_token=tokens["refresh_token"],
        scopes=scopes,
        expires_at=expiry.isoformat(),
    )


def login(directory, host_id, owner, request_consent=False):
    if owner <= 0:
        raise ValueError("A positive Telegram owner ID is required")
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    if not stat.S_ISDIR(directory.stat().st_mode) or directory.stat().st_mode & 0o077:
        raise ValueError("Select a private directory with mode 0700")
    with (directory / "credentials.json.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        reg_file = directory / "registration.json"
        credential_file = directory / "credentials.json"
        registration = private_json(reg_file)
        if registration and registration.get("telegram_owner") != owner:
            raise ValueError(
                "This installation already belongs to another Telegram owner"
            )
        if not registration:
            registration["telegram_owner"] = owner
            registration["host_id"] = (host_id or uuid.uuid4()).urn
            atomic_json(reg_file, registration)
        if host_id and host_id.urn != registration["host_id"]:
            raise ValueError("The host ID differs from the saved FitLog installation")
        previous = private_json(credential_file)
        if previous and previous["client_id"] != registration.get("client_id"):
            raise ValueError(
                "The saved registration and credentials belong to different installations"
            )
        client_id, nonce, form = authorize(registration, previous, request_consent)
        registration["client_id"] = client_id
        atomic_json(
            reg_file, registration
        )  # A retry reuses this ID if code exchange fails.
        credentials = exchange(form, nonce, registration.get("subject"))
        credentials["telegram_owner"] = owner
        registration["subject"] = credentials["subject"]
        atomic_json(reg_file, registration)
        atomic_json(credential_file, credentials)
        if not credentials.get("access_token"):
            raise SystemExit(
                "Доступ к подписке отключён. Для включения повтори команду с --request-consent."
            )
        print(f"Подключено. Защищённый файл для FitLog: {credential_file}")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--directory", type=Path, default=Path.home() / ".config/fitlog-chatgpt"
    )
    parser.add_argument(
        "--telegram-owner",
        required=True,
        type=int,
        help="Telegram user ID allowed to use this ChatGPT plan",
    )
    parser.add_argument(
        "--host-id", type=uuid.UUID, help="Preallocated UUID of the target FitLog VM"
    )
    parser.add_argument(
        "--request-consent",
        action="store_true",
        help="Ask again for permission to use the plan",
    )
    args = parser.parse_args()
    os.umask(0o077)
    try:
        login(args.directory, args.host_id, args.telegram_owner, args.request_consent)
    except (ValueError, KeyError, OSError, RuntimeError, jwt.PyJWTError) as error:
        # Never echo HTTP response bodies or authorization URLs containing ID-token hints.
        parser.exit(
            1,
            f"Подключение не завершено ({type(error).__name__}). Проверь доступ к аккаунту, права каталога и повтори вход.\n",
        )
