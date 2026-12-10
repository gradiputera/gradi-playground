"""The read model: consumed events (inbox) and payments per day, in the reporting schema only.

Every statement uses bind parameters; no value is ever formatted into SQL.
"""

from dataclasses import dataclass
from datetime import date
from typing import Protocol

from sqlalchemy import Connection, Engine, text

PAYMENT_OUTCOMES = {"payment.succeeded.v1": "succeeded", "payment.failed.v1": "failed"}
NIGHTLY_RESET = "platform.sandbox-nightly-reset.v1"


@dataclass(frozen=True)
class Event:
    """What the read model needs from a verified CloudEvent. Never holds personal data."""

    id: str
    type: str
    # Set for payment events only: the payer and the UTC day of the event's time.
    user_id: str | None = None
    day: date | None = None


@dataclass(frozen=True)
class DayCount:
    day: date
    succeeded: int
    failed: int


class Store(Protocol):
    def record_event(self, event: Event) -> bool:
        """Applies the event once; returns False when its id was already processed."""
        ...

    def payments_per_day(self, user_id: str, start: date, end: date) -> list[DayCount]:
        """The caller's payment counts for each day in [start, end] that has any, ascending."""
        ...


def apply_event(connection: Connection, event: Event) -> bool:
    """Records the event in the inbox and updates the read model, inside the caller's transaction."""
    inserted = connection.execute(
        text(
            "insert into reporting.inbox (event_id, event_type) values (:event_id, :event_type)"
            " on conflict (event_id) do nothing returning event_id"
        ),
        {"event_id": event.id, "event_type": event.type},
    ).first()
    if inserted is None:
        return False
    outcome = PAYMENT_OUTCOMES.get(event.type)
    if outcome is not None:
        connection.execute(
            text(
                "insert into reporting.payments_daily (user_id, day, outcome, payments)"
                " values (cast(:user_id as uuid), :day, :outcome, 1)"
                " on conflict (user_id, day, outcome)"
                " do update set payments = reporting.payments_daily.payments + 1"
            ),
            {"user_id": event.user_id, "day": event.day, "outcome": outcome},
        )
    elif event.type == NIGHTLY_RESET:
        # Nightly sandbox reset (ADR 0011): the whole read model starts empty again.
        connection.execute(text("delete from reporting.payments_daily"))
    return True


class DatabaseStore:
    def __init__(self, engine: Engine) -> None:
        self._engine = engine

    def record_event(self, event: Event) -> bool:
        with self._engine.begin() as connection:
            return apply_event(connection, event)

    def payments_per_day(self, user_id: str, start: date, end: date) -> list[DayCount]:
        with self._engine.connect() as connection:
            rows = connection.execute(
                text(
                    "select day,"
                    " coalesce(sum(payments) filter (where outcome = 'succeeded'), 0) as succeeded,"
                    " coalesce(sum(payments) filter (where outcome = 'failed'), 0) as failed"
                    " from reporting.payments_daily"
                    " where user_id = cast(:user_id as uuid) and day between :start and :end"
                    " group by day order by day"
                ),
                {"user_id": user_id, "start": start, "end": end},
            ).all()
        return [DayCount(day=row.day, succeeded=int(row.succeeded), failed=int(row.failed)) for row in rows]
