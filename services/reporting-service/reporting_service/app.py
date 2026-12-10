"""HTTP API. POST /sandbox/reset runs its checks now and answers 501 until roadmap step 5."""

import json
import re
import time
import uuid
from collections.abc import Awaitable, Callable, Mapping
from datetime import UTC, date, datetime, timedelta
from typing import Annotated, Any

from fastapi import Depends, FastAPI, Header, Query, Request, Response
from fastapi.responses import JSONResponse
from starlette.concurrency import run_in_threadpool
from starlette.exceptions import HTTPException as StarletteHTTPException

from reporting_service import log
from reporting_service.auth import Identity, InvalidTokenError
from reporting_service.store import PAYMENT_OUTCOMES, Event, Store
from reporting_service.webhooks import verify_webhook

MAX_EVENT_BYTES = 256 * 1024
# GET /reports/payments-per-day: the default range is the last 30 days, and a range covers at most
# 92 days (both ends included).
DEFAULT_REPORT_DAYS = 30
MAX_REPORT_DAYS = 92
_ISO_DATE = re.compile(r"[0-9]{4}-[0-9]{2}-[0-9]{2}")
REALM = 'Bearer realm="reporting-service"'
_BEARER = re.compile(r"Bearer\s+(\S+)", re.IGNORECASE)


class UnauthorizedError(Exception):
    """A missing or invalid bearer token; the handler answers 401."""


def _error(status: int, code: str, message: str, headers: Mapping[str, str] | None = None) -> JSONResponse:
    return JSONResponse({"error": code, "message": message}, status_code=status, headers=headers)


def _not_implemented() -> JSONResponse:
    return _error(501, "not_implemented", "This endpoint is planned and not implemented yet.")


def _too_large() -> JSONResponse:
    return _error(413, "payload_too_large", "Request body too large.")


def _now() -> int:
    return int(time.time())


class InvalidEventError(Exception):
    """The verified body is not a CloudEvent this service can apply; the handler answers 400."""


def _parse_event(body: bytes) -> Event:
    """Reads only id, type and, for payment events, data.user_id and time. Nothing else is kept."""
    try:
        document: Any = json.loads(body)
    except (UnicodeDecodeError, json.JSONDecodeError) as err:
        raise InvalidEventError("body is not JSON") from err
    if not isinstance(document, dict):
        raise InvalidEventError("body is not a JSON object")
    event_id, event_type = document.get("id"), document.get("type")
    if not isinstance(event_id, str) or not event_id or not isinstance(event_type, str) or not event_type:
        raise InvalidEventError("id and type must be non-empty strings")
    if event_type not in PAYMENT_OUTCOMES:
        return Event(id=event_id, type=event_type)

    data, sent = document.get("data"), document.get("time")
    user_id = data.get("user_id") if isinstance(data, dict) else None
    if not isinstance(user_id, str) or not isinstance(sent, str):
        raise InvalidEventError("payment events need data.user_id and time")
    try:
        user = uuid.UUID(user_id)
        moment = datetime.fromisoformat(sent)
    except ValueError as err:
        raise InvalidEventError("data.user_id must be a UUID and time an RFC 3339 timestamp") from err
    if moment.tzinfo is None:
        raise InvalidEventError("time must carry a UTC offset")
    return Event(id=event_id, type=event_type, user_id=str(user), day=moment.astimezone(UTC).date())


def _parse_day(value: str) -> date:
    if not _ISO_DATE.fullmatch(value):
        raise ValueError(value)
    return date.fromisoformat(value)


def create_app(
    verify_token: Callable[[str], Identity],
    webhook_key: bytes,
    store: Store,
    now: Callable[[], int] = _now,
) -> FastAPI:
    """verify_token checks a bearer token; webhook_key is the dispatcher's key; store holds the read
    model; now is for the tests."""
    app = FastAPI(title="reporting-service", openapi_url=None, docs_url=None, redoc_url=None)

    # Logs method, route, status and duration only: no headers, tokens, bodies or user ids.
    @app.middleware("http")
    async def log_requests(request: Request, call_next: Callable[[Request], Awaitable[Response]]) -> Response:
        start = time.perf_counter()
        response = await call_next(request)
        log.info(
            "request",
            method=request.method,
            route=getattr(request.scope.get("route"), "path", "unmatched"),
            status=response.status_code,
            duration_ms=round((time.perf_counter() - start) * 1000),
        )
        return response

    # A plain function, so FastAPI runs it in a worker thread: the JWKS fetch never blocks the loop.
    def authenticate(authorization: Annotated[str | None, Header()] = None) -> Identity:
        match = _BEARER.fullmatch(authorization or "")
        if match is None:
            raise UnauthorizedError("missing bearer token")
        try:
            return verify_token(match.group(1))
        except InvalidTokenError as err:
            raise UnauthorizedError("invalid token") from err

    caller = Annotated[Identity, Depends(authenticate)]

    @app.exception_handler(UnauthorizedError)
    async def unauthorized(_request: Request, exc: UnauthorizedError) -> JSONResponse:
        return _error(401, "unauthorized", str(exc), {"WWW-Authenticate": REALM})

    # Unknown paths answer 404 and known paths with another method 405, as JSON.
    @app.exception_handler(StarletteHTTPException)
    async def http_error(_request: Request, exc: StarletteHTTPException) -> JSONResponse:
        if exc.status_code == 404:
            return _error(404, "not_found", "No such route.")
        if exc.status_code == 405:
            return _error(405, "method_not_allowed", "Method not allowed.", exc.headers)
        return _error(exc.status_code, "http_error", "Request failed.")

    # Errors never leak details to the caller or into the logs.
    @app.exception_handler(Exception)
    async def internal_error(_request: Request, exc: Exception) -> JSONResponse:
        log.error("unhandled error", error=type(exc).__name__)
        return _error(500, "internal_error", "Internal error.")

    @app.get("/health")
    def health() -> dict[str, str]:
        return {"status": "ok"}

    # Dispatcher webhooks: only a valid Standard Webhooks signature within the tolerance gets past
    # this point. The raw body is read as bytes, because the signature covers its exact bytes.
    # A verified event is applied once (inbox) and acknowledged with 204, also for event types that
    # change nothing here; only a body that is not a usable CloudEvent gets 400 (and is redelivered).
    @app.post("/events")
    async def events(request: Request) -> Response:
        declared = request.headers.get("content-length", "")
        if declared.isdigit() and int(declared) > MAX_EVENT_BYTES:
            return _too_large()
        body = bytearray()
        async for chunk in request.stream():
            body += chunk
            if len(body) > MAX_EVENT_BYTES:
                return _too_large()
        reason = verify_webhook(
            webhook_key,
            request.headers.get("webhook-id"),
            request.headers.get("webhook-timestamp"),
            request.headers.get("webhook-signature"),
            bytes(body),
            now(),
        )
        if reason is not None:
            log.warn("webhook rejected", reason=reason)
            return _error(401, "unauthorized", "invalid webhook signature")
        try:
            event = _parse_event(bytes(body))
        except InvalidEventError as err:
            log.warn("event rejected", reason=str(err))
            return _error(400, "invalid_event", str(err))
        applied = await run_in_threadpool(store.record_event, event)
        log.info("event consumed", event_type=event.type, duplicate=not applied)
        return Response(status_code=204)

    @app.get("/reports/payments-per-day")
    def payments_per_day(
        identity: caller,
        start: Annotated[str | None, Query(alias="from")] = None,
        end: Annotated[str | None, Query(alias="to")] = None,
    ) -> JSONResponse:
        try:
            last = _parse_day(end) if end is not None else datetime.fromtimestamp(now(), UTC).date()
            first = _parse_day(start) if start is not None else last - timedelta(days=DEFAULT_REPORT_DAYS - 1)
        except ValueError:
            return _error(400, "invalid_request", "from and to must be dates in the form YYYY-MM-DD.")
        if first > last:
            return _error(400, "invalid_request", "from must not be after to.")
        if (last - first).days + 1 > MAX_REPORT_DAYS:
            return _error(400, "invalid_request", f"The range covers at most {MAX_REPORT_DAYS} days.")
        days = store.payments_per_day(identity.user_id, first, last)
        return JSONResponse(
            {
                "from": first.isoformat(),
                "to": last.isoformat(),
                "days": [
                    {"day": d.day.isoformat(), "succeeded": d.succeeded, "failed": d.failed} for d in days
                ],
            }
        )

    # Planned endpoint: authenticated now, implemented by a later change (roadmap step 5).

    @app.post("/sandbox/reset")
    def sandbox_reset(_caller: caller) -> JSONResponse:
        return _not_implemented()

    return app
