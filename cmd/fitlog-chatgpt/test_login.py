"""Offline acceptance checks for local ChatGPT account provisioning."""

import base64
import hashlib
import io
import json
import time
from http.client import HTTPConnection
from pathlib import Path
import tempfile
import threading
import unittest
from unittest.mock import patch
from urllib.parse import parse_qs, urlencode, urlsplit

import login
from cryptography.hazmat.primitives.asymmetric import rsa


class LoginTest(unittest.TestCase):
    def test_browser_callback_uses_pkce_and_pins_returning_client(self):
        requests = []

        def open_browser(url):
            params = parse_qs(urlsplit(url).query)
            requests.append(params)

            def callback():
                redirect = urlsplit(params["redirect_uri"][0])
                connection = HTTPConnection(redirect.hostname, redirect.port, timeout=5)
                try:
                    query = urlencode(
                        {"code": "authorization-code", "state": params["state"][0]}
                    )
                    connection.request("GET", redirect.path + "?" + query)
                    connection.getresponse().read()
                finally:
                    connection.close()

            threading.Thread(target=callback, daemon=True).start()
            return True

        with patch.object(login.webbrowser, "open", side_effect=open_browser):
            client, nonce, form = login.authorize(
                {"host_id": "permanent", "client_id": "existing"}, {}
            )
        params = requests[0]
        self.assertEqual(client, "existing")
        self.assertEqual(params["nonce"], [nonce])
        self.assertEqual(form["redirect_uri"], params["redirect_uri"][0])
        self.assertEqual(form["client_id"], client)
        self.assertEqual(form["resource"], login.RESOURCE)
        expected = (
            base64.urlsafe_b64encode(
                hashlib.sha256(form["code_verifier"].encode()).digest()
            )
            .decode()
            .rstrip("=")
        )
        self.assertEqual(params["code_challenge"], [expected])
        self.assertNotIn("agent_name_hint", params)

    def test_rejected_new_grant_keeps_old_credentials(self):
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            login.atomic_json(
                directory / "registration.json",
                {
                    "host_id": "host",
                    "client_id": "client",
                    "subject": "owner",
                    "telegram_owner": 123,
                },
            )
            previous = {"client_id": "client", "refresh_token": "old"}
            login.atomic_json(directory / "credentials.json", previous)
            with patch.object(
                login, "authorize", return_value=("client", "nonce", {})
            ), patch.object(
                login, "exchange", side_effect=ValueError("declined")
            ) as exchange:
                with self.assertRaises(ValueError):
                    login.login(directory, None, 123)
                exchange.assert_called_once_with({}, "nonce", "owner")
            self.assertEqual(
                login.private_json(directory / "credentials.json"), previous
            )

    def test_signed_identity_and_plan_permission(self):
        key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
        now = int(time.time())
        claims = {
            "iss": login.ISSUER,
            "aud": "client",
            "sub": "owner",
            "iat": now,
            "exp": now + 300,
            "nonce": "nonce",
        }

        def exchange(overrides=None, scopes=login.PLAN_SCOPES):
            id_token = login.jwt.encode(
                claims | (overrides or {}), key, algorithm="RS256"
            )
            response = {
                "id_token": id_token,
                "token_type": "Bearer",
                "scope": " ".join(scopes),
                "access_token": "test-access",
                "refresh_token": "test-refresh",
                "expires_in": 3600,
            }
            with patch.object(
                login, "urlopen", return_value=io.BytesIO(json.dumps(response).encode())
            ), patch.object(login.jwt, "PyJWKClient") as jwks:
                jwks.return_value.get_signing_key_from_jwt.return_value.key = (
                    key.public_key()
                )
                return login.exchange({"client_id": "client"}, "nonce", "owner")

        self.assertEqual(exchange()["refresh_token"], "test-refresh")
        self.assertNotIn("access_token", exchange(scopes={"openid"}))
        for override in [
            {"sub": "other"},
            {"nonce": "different"},
            {"aud": "other"},
            {"iss": "other"},
            {"exp": now - 1},
        ]:
            with self.subTest(claim=override), self.assertRaises(
                (ValueError, login.jwt.InvalidTokenError)
            ):
                exchange(override)


if __name__ == "__main__":
    unittest.main()
