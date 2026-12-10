#!/usr/bin/env bash
# End-to-end check of roadmap step 4 against the local Supabase stack:
# payment -> ledger -> outboxes -> pgmq -> dispatcher -> notification (email) and reporting.
#
# Prerequisites: the local stack is running with Mailpit (`npx -y supabase@3.2.0 start` from the
# repository root), plus Go, Java 25 with Maven, Node.js 24, uv, openssl, curl and docker.
# Run from the repository root: `bash scripts/e2e-eventing.sh`.
#
# Every credential below is a local-only value from supabase/seed.sql or a throwaway key pair
# generated for this run. Nothing here is a real credential.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WORK="$(mktemp -d)"
DB_CONTAINER="supabase_db_gradi-playground"
SUPABASE_CLI="${SUPABASE_CLI:-npx -y supabase@3.2.0}"
PIDS=()

log() { printf '[e2e] %s\n' "$*"; }
fail() { printf '[e2e] FAIL: %s\n' "$*" >&2; exit 1; }

cleanup() {
  for pid in "${PIDS[@]}"; do kill "$pid" 2>/dev/null || true; done
  wait 2>/dev/null || true
  rm -rf "$WORK"
}
trap cleanup EXIT

sql() { docker exec -i "$DB_CONTAINER" psql -U postgres -d postgres -v ON_ERROR_STOP=1 -tA -c "$1"; }
json() { node -e "const v=JSON.parse(require('fs').readFileSync(0,'utf8'));const r=($1);process.stdout.write(String(r))"; }

# --- Local stack -------------------------------------------------------------------------------
cd "$ROOT"
eval "$($SUPABASE_CLI status -o env 2>/dev/null)"
[ -n "${API_URL:-}" ] || fail "the local Supabase stack is not running"
curl -fsS -o /dev/null http://127.0.0.1:54324/api/v1/messages || fail "Mailpit is not running (start the stack without -x mailpit)"

db_url() { printf 'postgres://%s_service:local-dev-only-%s@127.0.0.1:54322/postgres' "$1" "$1"; }
whsec() { printf 'whsec_%s' "$(printf 'local-dev-only-%s' "$1" | base64 | tr -d '\n')"; }

# --- Throwaway service-token key pair (ADR 0015) -----------------------------------------------
openssl ecparam -name prime256v1 -genkey -noout 2>/dev/null \
  | openssl pkcs8 -topk8 -nocrypt -out "$WORK/payment-private.pem"
openssl ec -in "$WORK/payment-private.pem" -pubout -out "$WORK/payment-public.pem" 2>/dev/null

# --- Build -------------------------------------------------------------------------------------
log "building services"
(cd services/ledger-service && mvn -B -q -DskipTests package)
(cd services/payment-service && go build -o "$WORK/payment-service" .)
(cd services/notification-service && npm ci --no-audit --no-fund --silent)
(cd services/reporting-service && uv sync --locked --quiet)

# --- Start -------------------------------------------------------------------------------------
log "starting services"
(cd services/ledger-service && PORT=8082 DATABASE_URL="$(db_url ledger)" SUPABASE_URL="$API_URL" \
  PAYMENT_SERVICE_PUBLIC_KEY="$(cat "$WORK/payment-public.pem")" \
  exec java -jar target/ledger-service.jar >"$WORK/ledger.log" 2>&1) &
PIDS+=($!)
(PORT=8083 DATABASE_URL="$(db_url payment)" SUPABASE_URL="$API_URL" LEDGER_URL=http://127.0.0.1:8082 \
  SERVICE_TOKEN_PRIVATE_KEY="$(cat "$WORK/payment-private.pem")" \
  exec "$WORK/payment-service" >"$WORK/payment.log" 2>&1) &
PIDS+=($!)
(cd services/notification-service && PORT=8084 DATABASE_URL="$(db_url notification)" SUPABASE_URL="$API_URL" \
  WEBHOOK_SECRET="$(whsec notification)" SMTP_HOST=127.0.0.1 SMTP_PORT=54325 SMTP_SECURE=false \
  MAIL_FROM="gradi-playground <sandbox@localhost>" \
  exec node --disable-warning=ExperimentalWarning src/main.ts >"$WORK/notification.log" 2>&1) &
PIDS+=($!)
(cd services/reporting-service && PORT=8085 DATABASE_URL="$(db_url reporting)" SUPABASE_URL="$API_URL" \
  WEBHOOK_SECRET="$(whsec reporting)" \
  exec uv run --no-sync python -m reporting_service.main >"$WORK/reporting.log" 2>&1) &
PIDS+=($!)

show_logs() { for f in "$WORK"/*.log; do printf '\n--- %s\n' "$(basename "$f")"; tail -n 40 "$f"; done; }
for port in 8082 8083 8084 8085; do
  for _ in $(seq 1 120); do
    curl -fs -o /dev/null "http://127.0.0.1:$port/health" && continue 2
    sleep 1
  done
  show_logs
  fail "service on port $port did not become healthy"
done
log "all four services are healthy"

# --- Point the dispatcher at the consumers -----------------------------------------------------
# Docker Desktop resolves host.docker.internal inside containers; on Linux use the gateway address.
if docker exec "$DB_CONTAINER" getent hosts host.docker.internal >/dev/null 2>&1; then
  HOST_FROM_DB=host.docker.internal
else
  HOST_FROM_DB="$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.Gateway}}{{end}}' "$DB_CONTAINER" | head -n 1)"
fi
sql "update eventbus.consumers set endpoint_url = 'http://$HOST_FROM_DB:8084/events' where consumer_group = 'notification';
     update eventbus.consumers set endpoint_url = 'http://$HOST_FROM_DB:8085/events' where consumer_group = 'reporting';" >/dev/null
dlq_before="$(sql "select (select count(*) from pgmq.q_evt_notification_dlq) + (select count(*) from pgmq.q_evt_reporting_dlq)")"

# --- A guest user ------------------------------------------------------------------------------
signup="$(curl -fsS -X POST "$API_URL/auth/v1/signup" -H "apikey: $PUBLISHABLE_KEY" \
  -H 'Content-Type: application/json' -d '{}')"
TOKEN="$(printf '%s' "$signup" | json 'v.access_token')"
USER_ID="$(printf '%s' "$signup" | json 'v.user.id')"
RECIPIENT="e2e-$(date +%s)-$RANDOM@example.com"
TODAY="$(date -u +%F)"

pay() { # pay <idempotency key> <scenario> <recipient json value> -> prints "<status> <body>"
  curl -sS -o "$WORK/body.json" -w '%{http_code}' -X POST http://127.0.0.1:8083/payments \
    -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: $1" -H 'Content-Type: application/json' \
    -H 'traceparent: 00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01' \
    -d "{\"amount_minor\":1250,\"currency\":\"USD\",\"scenario\":\"$2\",\"recipient_email\":$3}"
  printf ' '
  cat "$WORK/body.json"
}
expect_payment() { # expect_payment <status> <outcome> <pay output>
  local status="${3%% *}" body="${3#* }"
  [ "$status" = "$1" ] || { show_logs; fail "expected HTTP $1, got $status: $body"; }
  [ "$(printf '%s' "$body" | json 'v.outcome')" = "$2" ] || fail "expected outcome $2: $body"
}

# --- Payments ----------------------------------------------------------------------------------
log "creating one payment per scenario"
expect_payment 201 succeeded "$(pay e2e-success success "\"$RECIPIENT\"")"
expect_payment 201 failed "$(pay e2e-declined declined "\"$RECIPIENT\"")"
expect_payment 201 failed "$(pay e2e-timeout timeout null)"
expect_payment 201 failed "$(pay e2e-insufficient insufficient_funds null)"
expect_payment 200 succeeded "$(pay e2e-success success "\"$RECIPIENT\"")"
log "payments created; the repeated key returned the original payment"

# --- Ledger ------------------------------------------------------------------------------------
entries="$(sql "select count(*) from ledger.journal_entries where user_id = '$USER_ID'")"
[ "$entries" = 3 ] || fail "expected 3 journal entries (payment, timeout payment and its reversal), got $entries"
unbalanced="$(sql "select count(*) from (select e.id from ledger.journal_entries e join ledger.journal_lines l on l.entry_id = e.id
                   where e.user_id = '$USER_ID' group by e.id having sum(l.debit_minor) <> sum(l.credit_minor)) x")"
[ "$unbalanced" = 0 ] || fail "found $unbalanced unbalanced entries"
log "ledger: 3 balanced entries"

# --- Delivery: email and report ----------------------------------------------------------------
log "waiting for the dispatcher (every 5 seconds)"
emails=0
report=""
for _ in $(seq 1 90); do
  emails="$(curl -fsS "http://127.0.0.1:54324/api/v1/search?query=to:$RECIPIENT" | json 'v.messages_count')"
  report="$(curl -fsS "http://127.0.0.1:8085/reports/payments-per-day?from=$TODAY&to=$TODAY" \
    -H "Authorization: Bearer $TOKEN" | json "JSON.stringify(v.days)")"
  [ "$emails" = 2 ] && [ "$report" = "[{\"day\":\"$TODAY\",\"succeeded\":1,\"failed\":3}]" ] && break
  sleep 1
done
[ "$emails" = 2 ] || { show_logs; fail "expected 2 emails to the recipient in Mailpit, got $emails"; }
[ "$report" = "[{\"day\":\"$TODAY\",\"succeeded\":1,\"failed\":3}]" ] || { show_logs; fail "unexpected report: $report"; }
log "notification: 2 emails in Mailpit; reporting: 1 succeeded and 3 failed today"

dlq_after="$(sql "select (select count(*) from pgmq.q_evt_notification_dlq) + (select count(*) from pgmq.q_evt_reporting_dlq)")"
[ "$dlq_after" = "$dlq_before" ] || fail "dead-letter queues grew from $dlq_before to $dlq_after"
log "no message was dead-lettered"
log "PASS"
