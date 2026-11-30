#!/usr/bin/env python3
"""Provision and verify the three accounts against the isolated Item #8 BFF."""

import fcntl
import http.client
import json
import os
from pathlib import Path
import secrets
import stat
import subprocess
import sys
import tempfile
import uuid


LOCAL = Path(__file__).resolve().parents[1] / "tmp" / "item8-rongcloud"
ACCOUNTS = LOCAL / "accounts.json"
USERS = [f"item8-im-{name}@example.test" for name in ("alice", "bob", "carol")]
DEVICE = "item8-local-smoke"
PORT = 18088


def require(condition, message):
    if not condition:
        raise SystemExit(message)


def database_users():
    result = subprocess.run(
        ["docker", "exec", "item8-rongcloud-pg", "psql", "-XAt", "-F", "\t", "-U", "postgres", "-d", "item8_rongcloud",
         "-c", "SELECT email, user_id FROM users WHERE deleted_at IS NULL ORDER BY email"],
        capture_output=True, text=True, check=False,
    )
    require(result.returncode == 0, "Cannot verify the isolated Item #8 database.")
    rows = [tuple(row.split("\t")) for row in result.stdout.splitlines()]
    users = dict(rows)
    require(len(users) == len(rows) and users.keys() <= set(USERS),
            "Unexpected or duplicate users in the isolated database.")
    return users


def save(accounts):
    with tempfile.NamedTemporaryFile(mode="w", dir=LOCAL, delete=False) as tmp:
        json.dump(accounts, tmp, indent=2)
        tmp.write("\n")
    os.replace(tmp.name, ACCOUNTS)


def request(method, path, payload=None, headers=None):
    conn = http.client.HTTPConnection("127.0.0.1", PORT, timeout=15)
    try:
        conn.request(method, "/api/v1/" + path, json.dumps(payload) if payload is not None else None,
                     {"Content-Type": "application/json", **(headers or {})})
        result = conn.getresponse()
        return result.status, json.loads(result.read(1 << 20))
    finally:
        conn.close()


def status_ok(status, envelope):
    return status == 200 and envelope.get("code") == 0


def seed(existing, accounts):
    for email in USERS:
        if email in existing:
            require(existing[email] == accounts[email].get("user_id"), f"{email} exists outside this fixture.")
            print(f"{email} already provisioned")
            continue
        status, envelope = request("POST", "user/register", {
            "email": email, "username": email.split("@")[0], "password": accounts[email]["password"],
            "platform": "android", "device_id": DEVICE,
        })
        require(status_ok(status, envelope), f"{email} register HTTP {status}.")
        user = envelope["data"]["user"]
        require(user["email"] == email and database_users().get(email) == user["user_id"],
                "Registration did not land in the isolated database.")
        accounts[email]["user_id"] = user["user_id"]
        save(accounts)
        print(f"{email} provisioned")


def verify(existing, accounts):
    require(existing == {email: accounts[email].get("user_id") for email in USERS},
            "The isolated database must contain exactly the three fixture identities before issuance.")
    require(len(set(existing.values())) == 3 and all(str(uuid.UUID(uid, version=4)) == uid for uid in existing.values()),
            "Expected three distinct canonical UUIDv4 identities.")

    headers = {}
    for email in USERS:
        status, envelope = request("POST", "user/login", {
            "username": email, "password": accounts[email]["password"], "device_id": DEVICE, "platform": "android",
        })
        require(status_ok(status, envelope), f"{email} login HTTP {status}.")
        data = envelope["data"]
        user = data["user"]
        require(user["email"] == email and user["user_id"] == user["id"] == existing[email],
                "Login identity differs from the isolated fixture.")
        headers[email] = {
            "Authorization": "Bearer " + data["token"], "X-Session-ID": data["session_id"], "X-Device-ID": DEVICE,
        }
        print(f"{email} login HTTP 200, identity verified")

    for email, peer in zip(USERS, USERS[1:] + USERS[:1]):
        status, envelope = request("GET", "im/users/search?q=" + existing[peer], headers=headers[email])
        items = (envelope.get("data") or {}).get("items") or []
        require(status_ok(status, envelope) and [item["user_id"] for item in items] == [existing[peer]],
                f"{email} peer lookup did not return the peer's App UUID (HTTP {status}).")
    print("Private chat peer lookup returned the expected UUID for each account.")

    failed = False
    for email in USERS:
        outcomes = []
        stable = True
        for _ in range(2):
            status, envelope = request("POST", "im/session", headers=headers[email])
            outcomes.append(status)
            data = envelope.get("data") or {}
            stable = (stable and status_ok(status, envelope) and data.get("user_id") == existing[email]
                      and isinstance(data.get("token"), str) and bool(data["token"]))
        print(f"{email} IM HTTP {outcomes[0]}/{outcomes[1]}, identity stable={stable}")
        failed = failed or not stable
    require(not failed, "IM verification failed.")
    print("Three distinct IM identities verified.")


def main():
    require(len(sys.argv) == 2 and sys.argv[1] in ("seed", "verify"),
            "Usage: python3 scripts/item8-rongcloud-accounts.py seed|verify")
    os.umask(0o077)
    LOCAL.mkdir(parents=True, exist_ok=True)
    with (LOCAL / "accounts.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        existing = database_users()
        if not ACCOUNTS.exists():
            require(sys.argv[1] == "seed" and not existing, "Initialize with seed and an empty isolated database.")
            save({email: {"password": secrets.token_urlsafe(24)} for email in USERS})
        require(stat.S_IMODE(ACCOUNTS.lstat().st_mode) == 0o600 and ACCOUNTS.is_file() and not ACCOUNTS.is_symlink(),
                "The account file must be a regular file with mode 0600.")
        accounts = json.loads(ACCOUNTS.read_text())
        require(set(accounts) == set(USERS), "Fixture account file has unexpected usernames.")
        (seed if sys.argv[1] == "seed" else verify)(existing, accounts)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, TypeError, http.client.HTTPException):
        raise SystemExit("Item #8 failed to read local state or a valid HTTP response.") from None
