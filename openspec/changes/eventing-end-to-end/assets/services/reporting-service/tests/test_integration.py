"""Runs against the local Supabase stack.

Skipped unless REPORTING_TEST_DATABASE_URL, REPORTING_TEST_SUPABASE_URL and REPORTING_TEST_SUPABASE_KEY
are set (the reporting-service CI workflow sets them).
"""

import base64
import json
import os
import uuid
from collections.abc import Iterator
from datetime import UTC, date, datetime
from typing import Any

import httpx2
import pytest
from fastapi.testclient import TestClient
from sqlalchemy import Engine, exc, text

from reporting_service.app import create_app
from reporting_service.auth import JwksKeys, TokenVerifier, issuer_for
from reporting_service.db import create_db_engine, migrate
from reporting_service.store import DatabaseStore, Event, apply_event
from reporting_service.webhooks import sign, webhook_key

DATABASE_URL = os.environ.get("REPORTING_TEST_DATABASE_URL", "")
SUPABASE_URL = os.environ.get("REPORTING_TEST_SUPABASE_URL", "")
SUPABASE_KEY = os.environ.get("REPORTING_TEST_SUPABASE_KEY", "")
KEY = webhook_key("whsec_" + base64.b64encode(b"test-only-reporting").decode())

pytestmark = pytest.mark.skipif(
    not (DATABASE_URL and SUPABASE_URL and SUPABASE_KEY), reason="integration environment not set"
)


@pytest.fixture
def engine() -> Iterator[Engine]:
    migrate(DATABASE_URL)
    engine = create_db_engine(DATABASE_URL)
    try:
        yield engine
    finally:
        engine.dispose()


def guest_token() -> tuple[str, str]:
    """Signs in a new anonymous user on the local stack; returns (access token, user id)."""
    signup = httpx2.post(
        f"{issuer_for(SUPABASE_URL)}/signup",
        headers={"apikey": SUPABASE_KEY, "content-type": "application/json"},
        content=b"{}",
        timeout=10,
    )
    assert signup.status_code == 200, "anonymous sign-in"
    body = signup.json()
    return body["access_token"], body["user"]["id"]


def real_client(engine: Engine) -> TestClient:
    issuer = issuer_for(SUPABASE_URL)
    verifier = TokenVerifier(JwksKeys(f"{issuer}/.well-known/jwks.json"), issuer)
    return TestClient(create_app(verifier, KEY, DatabaseStore(engine)))


def deliver(client: TestClient, document: dict[str, Any]) -> int:
    body = json.dumps(document).encode()
    now = int(datetime.now(UTC).timestamp())
    headers = {
        "content-type": "application/cloudevents+json",
        "webhook-id": document["id"],
        "webhook-timestamp": str(now),
        "webhook-signature": "v1," + sign(KEY, document["id"], now, body),
    }
    return client.post("/events", content=body, headers=headers).status_code


def payment_event(event_type: str, user_id: str, time: str) -> dict[str, Any]:
    outcome = "succeeded" if event_type == "payment.succeeded.v1" else "failed"
    return {
        "specversion": "1.0",
        "id": str(uuid.uuid4()),
        "source": "payment-service",
        "type": event_type,
        "time": time,
        "datacontenttype": "application/json",
        "traceparent": "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01",
        "site": "DC",
        "data": {
            "payment_id": str(uuid.uuid4()),
            "user_id": user_id,
            "amount_minor": 1250,
            "currency": "USD",
            "scenario": "success" if outcome == "succeeded" else "declined",
            "outcome": outcome,
            "recipient_email": None,
        },
    }


def test_applies_migrations_into_the_reporting_schema_and_a_rerun_is_a_no_op() -> None:
    migrate(DATABASE_URL)
    assert migrate(DATABASE_URL) == 0, "the second run applies nothing"
    engine = create_db_engine(DATABASE_URL)
    try:
        with engine.connect() as connection:
            tables = connection.execute(
                text(
                    "select to_regclass('reporting.inbox') is not null as inbox,"
                    " to_regclass('reporting.payments_daily') is not null as payments_daily,"
                    " to_regclass('reporting.alembic_version') is not null as history"
                )
            ).one()
            assert (tables.inbox, tables.payments_daily, tables.history) == (True, True, True)
            version = connection.execute(
                text("select version_num from reporting.alembic_version")
            ).scalar_one()
            assert version == "0002"
    finally:
        engine.dispose()


def test_refuses_the_role_access_to_other_schemas() -> None:
    engine = create_db_engine(DATABASE_URL)
    try:
        for schema in ("account", "ledger", "payment", "notification"):
            with engine.connect() as connection, pytest.raises(exc.DBAPIError) as raised:
                connection.execute(text(f"select 1 from {schema}.any_table"))  # noqa: S608 - fixed names
            assert raised.value.orig is not None
            assert raised.value.orig.args[0]["C"] == "42501", f"insufficient_privilege on {schema}"
    finally:
        engine.dispose()


def test_accepts_a_supabase_guest_token_through_the_jwks(engine: Engine) -> None:
    client = real_client(engine)
    assert client.post("/sandbox/reset").status_code == 401

    token, _user_id = guest_token()
    with_guest = client.post("/sandbox/reset", headers={"Authorization": f"Bearer {token}"})
    assert with_guest.status_code == 501


def test_builds_payments_per_day_from_signed_events_for_the_caller_only(engine: Engine) -> None:
    client = real_client(engine)
    token, user_id = guest_token()
    other_user = str(uuid.uuid4())
    today = datetime.now(UTC).date().isoformat()
    events = [
        payment_event("payment.succeeded.v1", user_id, f"{today}T00:00:01Z"),
        payment_event("payment.failed.v1", user_id, f"{today}T00:00:02Z"),
        payment_event("payment.succeeded.v1", user_id, "2026-01-05T23:30:00-02:00"),  # 2026-01-06 UTC
        payment_event("payment.succeeded.v1", other_user, f"{today}T00:00:03Z"),
    ]
    ledger_event = {
        "specversion": "1.0",
        "id": str(uuid.uuid4()),
        "source": "ledger-service",
        "type": "ledger.entry-posted.v1",
        "time": f"{today}T00:00:04Z",
        "datacontenttype": "application/json",
        "data": {"entry_id": str(uuid.uuid4()), "payment_id": str(uuid.uuid4()), "lines": []},
    }
    event_ids = [e["id"] for e in [*events, ledger_event]]
    auth = {"Authorization": f"Bearer {token}"}
    try:
        for event in events:
            assert deliver(client, event) == 204
        assert deliver(client, events[0]) == 204, "a duplicate delivery is acknowledged"

        report = client.get("/reports/payments-per-day", headers=auth)
        assert report.status_code == 200
        assert report.json()["to"] == today
        assert report.json()["days"] == [{"day": today, "succeeded": 1, "failed": 1}]

        older = client.get(
            "/reports/payments-per-day", params={"from": "2026-01-01", "to": "2026-01-31"}, headers=auth
        )
        assert older.json()["days"] == [{"day": "2026-01-06", "succeeded": 1, "failed": 0}]

        with engine.connect() as connection:
            before = connection.execute(text("select count(*) from reporting.payments_daily")).scalar_one()
        assert deliver(client, ledger_event) == 204
        with engine.connect() as connection:
            after = connection.execute(text("select count(*) from reporting.payments_daily")).scalar_one()
            recorded = connection.execute(
                text("select event_type from reporting.inbox where event_id = :id"),
                {"id": ledger_event["id"]},
            ).scalar_one()
        assert after == before, "ledger events change no summary"
        assert recorded == "ledger.entry-posted.v1"

        bad = client.get(
            "/reports/payments-per-day", params={"from": "2026-02-01", "to": "2026-01-01"}, headers=auth
        )
        assert bad.status_code == 400
    finally:
        with engine.begin() as connection:
            connection.execute(
                text(
                    "delete from reporting.payments_daily"
                    " where user_id in (cast(:a as uuid), cast(:b as uuid))"
                ),
                {"a": user_id, "b": other_user},
            )
            for event_id in event_ids:
                connection.execute(text("delete from reporting.inbox where event_id = :id"), {"id": event_id})


def test_nightly_reset_empties_the_read_model(engine: Engine) -> None:
    # Runs inside a transaction that is rolled back, so the shared local database keeps its rows.
    user_id = str(uuid.uuid4())
    with engine.connect() as connection:
        transaction = connection.begin()
        try:
            payment = Event(
                id=str(uuid.uuid4()), type="payment.succeeded.v1", user_id=user_id, day=date(2026, 1, 6)
            )
            assert apply_event(connection, payment) is True
            reset = Event(id=str(uuid.uuid4()), type="platform.sandbox-nightly-reset.v1")
            assert apply_event(connection, reset) is True
            assert apply_event(connection, reset) is False, "the inbox stops a second reset"
            left = connection.execute(text("select count(*) from reporting.payments_daily")).scalar_one()
            assert left == 0
        finally:
            transaction.rollback()
