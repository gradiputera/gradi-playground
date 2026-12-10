import base64
import json
from datetime import date
from typing import Any

from fastapi.testclient import TestClient

from reporting_service.app import MAX_EVENT_BYTES, create_app
from reporting_service.auth import Identity, InvalidTokenError
from reporting_service.store import DayCount, Event
from reporting_service.webhooks import sign, webhook_key

KEY = webhook_key("whsec_" + base64.b64encode(b"test-only-reporting").decode())
NOW = 1_800_000_000  # 2027-01-15T08:00:00Z
USER = "8d3e6f1c-5b2a-4c7e-9f10-2a3b4c5d6e7f"


class FakeStore:
    """Records what the HTTP layer hands to the store; the SQL has its own integration tests."""

    def __init__(self) -> None:
        self.events: list[Event] = []
        self.queries: list[tuple[str, date, date]] = []

    def record_event(self, event: Event) -> bool:
        duplicate = any(e.id == event.id for e in self.events)
        self.events.append(event)
        return not duplicate

    def payments_per_day(self, user_id: str, start: date, end: date) -> list[DayCount]:
        self.queries.append((user_id, start, end))
        return [DayCount(day=date(2027, 1, 14), succeeded=2, failed=1)]


def stand_in_verifier(token: str) -> Identity:
    """Stand-in for the JWKS verifier, which has its own tests."""
    if token != "good-token":
        raise InvalidTokenError("invalid token")
    return Identity(user_id=USER, anonymous=True)


store = FakeStore()
client = TestClient(create_app(stand_in_verifier, KEY, store, now=lambda: NOW))
AUTH = {"Authorization": "Bearer good-token"}


def signed(msg_id: str, body: bytes) -> dict[str, str]:
    return {
        "content-type": "application/cloudevents+json",
        "webhook-id": msg_id,
        "webhook-timestamp": str(NOW),
        "webhook-signature": "v1," + sign(KEY, msg_id, NOW, body),
    }


def deliver(document: Any) -> int:
    body = json.dumps(document).encode()
    return client.post("/events", content=body, headers=signed("msg-1", body)).status_code


def payment_event(event_id: str, event_type: str = "payment.succeeded.v1") -> dict[str, Any]:
    return {
        "specversion": "1.0",
        "id": event_id,
        "source": "payment-service",
        "type": event_type,
        "time": "2027-01-15T01:30:00+07:00",
        "datacontenttype": "application/json",
        "data": {"payment_id": "p-1", "user_id": USER.upper(), "recipient_email": "a@example.com"},
    }


def test_serves_health_without_a_token() -> None:
    res = client.get("/health")
    assert res.status_code == 200
    assert res.headers["content-type"].startswith("application/json")
    assert res.json() == {"status": "ok"}


def test_requires_a_token_on_reports_and_sandbox_reset() -> None:
    for method, path in (("POST", "/sandbox/reset"), ("GET", "/reports/payments-per-day")):
        anonymous = client.request(method, path)
        assert anonymous.status_code == 401
        assert anonymous.headers["www-authenticate"] == 'Bearer realm="reporting-service"'

        bad = client.request(method, path, headers={"Authorization": "Bearer bad-token"})
        assert bad.status_code == 401


def test_sandbox_reset_answers_501_with_a_token() -> None:
    res = client.post("/sandbox/reset", headers=AUTH)
    assert res.status_code == 501
    assert res.json()["error"] == "not_implemented"


def test_accepts_only_correctly_signed_webhooks_on_events() -> None:
    body = b'{"specversion":"1.0","id":"evt-1","type":"ledger.entry-posted.v1"}'
    headers = signed("evt-1", body)
    before = len(store.events)

    unsigned = client.post("/events", content=body, headers={"content-type": "application/json"})
    assert unsigned.status_code == 401

    tampered = client.post("/events", content=body + b" ", headers=headers)
    assert tampered.status_code == 401
    assert len(store.events) == before, "rejected deliveries reach no store"

    valid = client.post("/events", content=body, headers=headers)
    assert valid.status_code == 204
    assert valid.content == b""
    assert store.events[-1] == Event(id="evt-1", type="ledger.entry-posted.v1")

    too_large = client.post("/events", content=b"x" * (MAX_EVENT_BYTES + 1), headers=headers)
    assert too_large.status_code == 413


def test_applies_payment_events_with_the_payer_and_the_utc_day() -> None:
    assert deliver(payment_event("evt-pay-1")) == 204
    # 01:30 at +07:00 is 18:30 the day before in UTC; the user id is normalised.
    assert store.events[-1] == Event(
        id="evt-pay-1", type="payment.succeeded.v1", user_id=USER, day=date(2027, 1, 14)
    )

    assert deliver(payment_event("evt-pay-2", "payment.failed.v1")) == 204
    assert store.events[-1].type == "payment.failed.v1"

    assert deliver(payment_event("evt-pay-1")) == 204, "a duplicate is acknowledged too"


def test_acknowledges_other_event_types_without_reading_their_data() -> None:
    for event_type in ("platform.sandbox-nightly-reset.v1", "something.else.v1"):
        assert deliver({"id": f"evt-{event_type}", "type": event_type}) == 204
        assert store.events[-1] == Event(id=f"evt-{event_type}", type=event_type)


def test_rejects_verified_bodies_that_are_not_usable_events_with_400() -> None:
    bad_payment = payment_event("evt-bad")
    bad_documents: list[Any] = [
        ["not", "an", "object"],
        {"type": "payment.succeeded.v1"},
        {"id": "", "type": "payment.succeeded.v1"},
        {"id": "evt-x", "type": 7},
        {**bad_payment, "data": {"user_id": "not-a-uuid"}},
        {**bad_payment, "data": None},
        {**bad_payment, "time": "yesterday"},
        {**bad_payment, "time": "2027-01-15T01:30:00"},
    ]
    before = len(store.events)
    for document in bad_documents:
        body = json.dumps(document).encode()
        res = client.post("/events", content=body, headers=signed("msg-x", body))
        assert res.status_code == 400, document
        assert res.json()["error"] == "invalid_event"
    not_json = b"{nope"
    assert client.post("/events", content=not_json, headers=signed("msg-y", not_json)).status_code == 400
    assert len(store.events) == before


def test_reports_payments_per_day_for_the_caller() -> None:
    res = client.get(
        "/reports/payments-per-day", params={"from": "2027-01-01", "to": "2027-01-15"}, headers=AUTH
    )
    assert res.status_code == 200
    assert res.json() == {
        "from": "2027-01-01",
        "to": "2027-01-15",
        "days": [{"day": "2027-01-14", "succeeded": 2, "failed": 1}],
    }
    assert store.queries[-1] == (USER, date(2027, 1, 1), date(2027, 1, 15))


def test_defaults_the_report_to_the_last_30_days() -> None:
    res = client.get("/reports/payments-per-day", headers=AUTH)
    assert res.status_code == 200
    assert (res.json()["from"], res.json()["to"]) == ("2026-12-17", "2027-01-15")

    only_to = client.get("/reports/payments-per-day", params={"to": "2027-01-10"}, headers=AUTH)
    assert (only_to.json()["from"], only_to.json()["to"]) == ("2026-12-12", "2027-01-10")


def test_rejects_invalid_report_ranges_with_400() -> None:
    queries = [
        {"from": "2027-01-16", "to": "2027-01-15"},
        {"from": "2026-10-15", "to": "2027-01-15"},  # 93 days
        {"from": "15-01-2027"},
        {"to": "20270115"},
        {"from": "2027-02-30"},
    ]
    for params in queries:
        res = client.get("/reports/payments-per-day", params=params, headers=AUTH)
        assert res.status_code == 400, params
        assert res.json()["error"] == "invalid_request"

    widest = client.get(
        "/reports/payments-per-day", params={"from": "2026-10-16", "to": "2027-01-15"}, headers=AUTH
    )
    assert widest.status_code == 200, "92 days, both ends included"


def test_answers_404_and_405_as_json() -> None:
    missing = client.get("/nope")
    assert missing.status_code == 404
    assert missing.json()["error"] == "not_found"

    wrong_method = client.get("/events")
    assert wrong_method.status_code == 405
    assert wrong_method.json()["error"] == "method_not_allowed"

    assert client.get("/docs").status_code == 404
    assert client.get("/openapi.json").status_code == 404
