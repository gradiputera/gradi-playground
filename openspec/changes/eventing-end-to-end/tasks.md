# Tasks

Execution rules (read first):
- Work on branch `feat/eventing-end-to-end` in `D:\Git\Gradi\gradi-playground`. It already holds the proposal commit. Use Bash (Git Bash) syntax as written; every command runs from the repository root unless a task says otherwise.
- `A` means `openspec/changes/eventing-end-to-end/assets`. Run `A=openspec/changes/eventing-end-to-end/assets` at the start of every shell you open.
- Every file to create or replace already exists, complete and tested, under `$A` at its repository path. Copy files only with the exact `cp` commands below. Never edit a copied file, and never write code yourself. If a check fails, stop and report; do not fix it.
- After finishing each task, change its `- [ ]` to `- [x]` in this file.
- Secret scan before every commit. Run it **after** `git add` and before `git commit`. It scans exactly what is staged:
  ```bash
  "/c/Users/vsiss/AppData/Local/Microsoft/WinGet/Packages/Gitleaks.Gitleaks_Microsoft.Winget.Source_8wekyb3d8bbwe/gitleaks.exe" git --staged --redact .
  ```
  It must print `no leaks found` and exit 0. Check the exit code; do not pipe the scan into another command. The repository-local git identity is already configured; do not change git config.
- Commit messages are exactly the text given in each task: a single line, with no trailer lines (no `Co-Authored-By`).
- The local Supabase stack runs in Docker. Start or restart it only with the commands in tasks 1.2 and 4.2. Never run `supabase db reset`, `supabase db push`, the `vercel` CLI, `terraform`, a force-push or a rebase. Never read or create `.env` files.
- Stop and report (do not guess or work around) only if:
  - a command in a task fails twice after re-reading the task;
  - a command is denied by a permission check;
  - task 1.1 finds a file changed on `main`;
  - an expected count or output in a task differs;
  - a check on the pull request fails.

## 1. Preflight

- [ ] 1.1 Bring in `main` and check that no file this change replaces has changed since the design was written:
  - Run `git fetch origin && git merge --no-edit origin/main`.
  - Run:
    ```bash
    A=openspec/changes/eventing-end-to-end/assets
    git diff --quiet 598bb01 HEAD -- $(cd "$A" && find . -type f | sed 's|^\./||') && echo UNCHANGED
    ```
    It must print `UNCHANGED`. If it prints nothing, stop and report the output of `git diff --stat 598bb01 HEAD -- $(cd "$A" && find . -type f | sed 's|^\./||')`.
  - Verify the tools: `go version`, `java -version` (25), `mvn -v`, `node -v` (24 or later), `uv --version`, `openssl version` and `docker info --format '{{.ServerVersion}}'` all succeed.
- [ ] 1.2 Make sure the local stack is running: `npx -y supabase@3.2.0 status`. If it reports that it is not running, run `npx -y supabase@3.2.0 start`. Verify: `npx -y supabase@3.2.0 status -o env | grep -c '^API_URL='` prints `1`.

## 2. payment-service (design D1, D2, D3, D5)

- [ ] 2.1 Copy the files:
  ```bash
  A=openspec/changes/eventing-end-to-end/assets
  cp -r "$A/services/payment-service/." services/payment-service/
  cp "$A/contracts/openapi/payment.yaml" contracts/openapi/payment.yaml
  cp "$A/.github/workflows/payment-service.yml" .github/workflows/payment-service.yml
  ```
  Verify:
  - this prints nothing:
    ```bash
    (cd "$A" && find services/payment-service contracts/openapi/payment.yaml .github/workflows/payment-service.yml -type f) | while read -r f; do cmp -s "$A/$f" "$f" || echo "DIFF $f"; done
    ```
  - `git add -A services/payment-service contracts/openapi/payment.yaml .github/workflows/payment-service.yml && git diff --cached --name-status | grep -c '^M'` prints `9`;
  - `git diff --cached --name-status | grep -c '^A'` prints `14`.
- [ ] 2.2 Run the checks from `services/payment-service`:
  - `test -z "$(gofmt -l .)"` exits 0, and `go vet ./...` exits 0;
  - `go test -count=1 ./...` prints only `ok` lines (and `[no test files]` lines);
  - the integration tests:
    ```bash
    eval "$(npx -y supabase@3.2.0 status -o env)"
    PAYMENT_TEST_DATABASE_URL="postgres://payment_service:local-dev-only-payment@127.0.0.1:54322/postgres" \
    PAYMENT_TEST_SUPABASE_URL="$API_URL" PAYMENT_TEST_SUPABASE_KEY="$PUBLISHABLE_KEY" \
      go test -count=1 -v ./internal/integration/ | grep -c -- '--- PASS'
    ```
    prints `7`, with no `--- FAIL` or `--- SKIP` in the full output.
- [ ] 2.3 Commit group 2 from the repository root: `git add -A services/payment-service contracts/openapi/payment.yaml .github/workflows/payment-service.yml openspec/changes/eventing-end-to-end/tasks.md`, run the secret scan, and commit with message `feat(payment-service): create payments, post them to the ledger and publish payment events`. Verify: `git status --porcelain` is empty.

## 3. ledger-service (design D1, D3, D4)

- [ ] 3.1 Copy the files:
  ```bash
  A=openspec/changes/eventing-end-to-end/assets
  cp -r "$A/services/ledger-service/." services/ledger-service/
  cp "$A/contracts/openapi/ledger.yaml" contracts/openapi/ledger.yaml
  cp "$A/.github/workflows/ledger-service.yml" .github/workflows/ledger-service.yml
  ```
  Verify:
  - this prints nothing:
    ```bash
    (cd "$A" && find services/ledger-service contracts/openapi/ledger.yaml .github/workflows/ledger-service.yml -type f) | while read -r f; do cmp -s "$A/$f" "$f" || echo "DIFF $f"; done
    ```
  - `git add -A services/ledger-service contracts/openapi/ledger.yaml .github/workflows/ledger-service.yml && git diff --cached --name-status | grep -c '^M'` prints `8`;
  - `git diff --cached --name-status | grep -c '^A'` prints `13`.
- [ ] 3.2 Run the build and tests from `services/ledger-service`:
  ```bash
  eval "$(npx -y supabase@3.2.0 status -o env)"
  LEDGER_TEST_DATABASE_URL="postgres://ledger_service:local-dev-only-ledger@127.0.0.1:54322/postgres" \
  LEDGER_TEST_SUPABASE_URL="$API_URL" LEDGER_TEST_SUPABASE_KEY="$PUBLISHABLE_KEY" \
    mvn -B verify
  ```
  Verify:
  - the output ends with `BUILD SUCCESS`, and its summary line is `Tests run: 49, Failures: 0, Errors: 0, Skipped: 0`;
  - `grep -o 'tests="[0-9]*" errors="0" skipped="0" failures="0"' target/surefire-reports/TEST-io.github.gradiputera.ledger.integration.LocalStackTest.xml` prints `tests="10" errors="0" skipped="0" failures="0"`.
- [ ] 3.3 Commit group 3 from the repository root: `git add -A services/ledger-service contracts/openapi/ledger.yaml .github/workflows/ledger-service.yml openspec/changes/eventing-end-to-end/tasks.md`, run the secret scan, and commit with message `feat(ledger-service): post payments with service tokens and publish ledger.entry-posted.v1`. Verify: `git status --porcelain` is empty (`target/` is gitignored).

## 4. notification-service (design D6, D8)

- [ ] 4.1 Copy the files:
  ```bash
  A=openspec/changes/eventing-end-to-end/assets
  cp -r "$A/services/notification-service/." services/notification-service/
  cp "$A/contracts/openapi/notification.yaml" contracts/openapi/notification.yaml
  cp "$A/.github/workflows/notification-service.yml" .github/workflows/notification-service.yml
  cp "$A/supabase/config.toml" supabase/config.toml
  ```
  Verify:
  - this prints nothing:
    ```bash
    (cd "$A" && find services/notification-service contracts/openapi/notification.yaml .github/workflows/notification-service.yml supabase/config.toml -type f) | while read -r f; do cmp -s "$A/$f" "$f" || echo "DIFF $f"; done
    ```
  - `git add -A services/notification-service contracts/openapi/notification.yaml .github/workflows/notification-service.yml supabase/config.toml && git diff --cached --name-status | grep -c '^M'` prints `14`;
  - `git diff --cached --name-status | grep -c '^A'` prints `9`.
- [ ] 4.2 Restart the local stack so Mailpit exposes its SMTP port: `npx -y supabase@3.2.0 stop`, then `npx -y supabase@3.2.0 start`. Verify: `docker ps --format '{{.Ports}}' | grep -c '54325->1025'` prints `1`.
- [ ] 4.3 Run the checks from `services/notification-service`:
  ```bash
  npm ci --no-audit --no-fund
  npm run typecheck
  eval "$(npx -y supabase@3.2.0 status -o env)"
  NOTIFICATION_TEST_DATABASE_URL="postgres://notification_service:local-dev-only-notification@127.0.0.1:54322/postgres" \
  NOTIFICATION_TEST_SUPABASE_URL="$API_URL" NOTIFICATION_TEST_SUPABASE_KEY="$PUBLISHABLE_KEY" \
  NOTIFICATION_TEST_SMTP_PORT=54325 NOTIFICATION_TEST_MAILPIT_URL="$MAILPIT_URL" \
    npm test
  ```
  Verify: the typecheck exits 0, and the test summary shows `ℹ tests 39`, `ℹ pass 39`, `ℹ fail 0` and `ℹ skipped 0`.
- [ ] 4.4 Commit group 4 from the repository root: `git add -A services/notification-service contracts/openapi/notification.yaml .github/workflows/notification-service.yml supabase/config.toml openspec/changes/eventing-end-to-end/tasks.md`, run the secret scan, and commit with message `feat(notification-service): send the payment email from verified events`. Verify: `git status --porcelain` is empty (`node_modules/` is gitignored).

## 5. reporting-service (design D7)

- [ ] 5.1 Copy the files:
  ```bash
  A=openspec/changes/eventing-end-to-end/assets
  cp -r "$A/services/reporting-service/." services/reporting-service/
  cp "$A/contracts/openapi/reporting.yaml" contracts/openapi/reporting.yaml
  cp "$A/.github/workflows/reporting-service.yml" .github/workflows/reporting-service.yml
  ```
  Verify:
  - this prints nothing:
    ```bash
    (cd "$A" && find services/reporting-service contracts/openapi/reporting.yaml .github/workflows/reporting-service.yml -type f) | while read -r f; do cmp -s "$A/$f" "$f" || echo "DIFF $f"; done
    ```
  - `git add -A services/reporting-service contracts/openapi/reporting.yaml .github/workflows/reporting-service.yml && git diff --cached --name-status | grep -c '^M'` prints `7`;
  - `git diff --cached --name-status | grep -c '^A'` prints `3`.
- [ ] 5.2 Run the checks from `services/reporting-service`:
  ```bash
  uv sync --locked
  uv run ruff check .
  uv run ruff format --check .
  uv run mypy
  eval "$(npx -y supabase@3.2.0 status -o env)"
  REPORTING_TEST_DATABASE_URL="postgres://reporting_service:local-dev-only-reporting@127.0.0.1:54322/postgres" \
  REPORTING_TEST_SUPABASE_URL="$API_URL" REPORTING_TEST_SUPABASE_KEY="$PUBLISHABLE_KEY" \
    uv run pytest
  ```
  Verify: Ruff prints `All checks passed!` and no files to reformat, mypy prints `Success: no issues found in 15 source files`, and pytest's last line starts with `28 passed in` (no `skipped`, `failed` or `error`).
- [ ] 5.3 Commit group 5 from the repository root: `git add -A services/reporting-service contracts/openapi/reporting.yaml .github/workflows/reporting-service.yml openspec/changes/eventing-end-to-end/tasks.md`, run the secret scan, and commit with message `feat(reporting-service): build payments per day from verified events`. Verify: `git status --porcelain` is empty.

## 6. End-to-end check (design D8)

- [ ] 6.1 Copy the files:
  ```bash
  A=openspec/changes/eventing-end-to-end/assets
  mkdir -p scripts
  cp "$A/scripts/e2e-eventing.sh" scripts/e2e-eventing.sh
  cp "$A/.github/workflows/eventing-e2e.yml" .github/workflows/eventing-e2e.yml
  ```
  Verify: `cmp "$A/scripts/e2e-eventing.sh" scripts/e2e-eventing.sh && cmp "$A/.github/workflows/eventing-e2e.yml" .github/workflows/eventing-e2e.yml && echo SAME` prints `SAME`.
- [ ] 6.2 Run `bash scripts/e2e-eventing.sh` from the repository root. It builds and starts the four services, makes the payments and checks every hop, which takes a few minutes. Verify: its last line is `[e2e] PASS`. Afterwards, `curl -fs -o /dev/null http://127.0.0.1:8083/health || echo STOPPED` prints `STOPPED`.
- [ ] 6.3 Commit group 6: `git add scripts/e2e-eventing.sh .github/workflows/eventing-e2e.yml openspec/changes/eventing-end-to-end/tasks.md`, run the secret scan, and commit with message `test: end-to-end check of the payment event flow`. Verify: `git status --porcelain` is empty.

## 7. Documentation (ADR 0015)

- [ ] 7.1 Copy the files:
  ```bash
  A=openspec/changes/eventing-end-to-end/assets
  for f in architecture/adr/0015-service-to-service-tokens.md architecture/adr/README.md docs/security/auth.md README.md CLAUDE.md openspec/config.yaml; do cp "$A/$f" "$f"; done
  ```
  Verify:
  - `for f in architecture/adr/0015-service-to-service-tokens.md architecture/adr/README.md docs/security/auth.md README.md CLAUDE.md openspec/config.yaml; do cmp -s "$A/$f" "$f" || echo "DIFF $f"; done` prints nothing;
  - `git diff --stat -- README.md CLAUDE.md` shows `README.md` with `4 insertions(+), 3 deletions(-)` and `CLAUDE.md` with `3 insertions(+), 1 deletion(-)`;
  - `grep -c "| 4 | Eventing end to end .* | Done |" README.md` prints `1`.
- [ ] 7.2 Commit group 7: `git add architecture/adr/0015-service-to-service-tokens.md architecture/adr/README.md docs/security/auth.md README.md CLAUDE.md openspec/config.yaml openspec/changes/eventing-end-to-end/tasks.md`, run the secret scan, and commit with message `docs: ADR 0015 service-to-service tokens and roadmap step 4 done`. Verify: `git status --porcelain` is empty.

## 8. Checks and pull request

- [ ] 8.1 Run the repository-wide checks:
  - every asset matches its copy; this prints nothing:
    ```bash
    A=openspec/changes/eventing-end-to-end/assets
    (cd "$A" && find . -type f | sed 's|^\./||') | while read -r f; do cmp -s "$A/$f" "$f" || echo "DIFF $f"; done
    ```
  - `npx -y @fission-ai/openspec@latest validate --all --strict` passes at the root, and in each of `services/payment-service`, `services/ledger-service`, `services/notification-service` and `services/reporting-service` (run it from each folder);
  - the contract check passes for each of the four services. For `<svc>` in `payment`, `ledger`, `notification` and `reporting`, run this; it must print `No breaking changes to report` and exit 0:
    ```bash
    MSYS_NO_PATHCONV=1 git show "origin/main:contracts/openapi/<svc>.yaml" > "$TEMP/<svc>-base.yaml"
    go run github.com/oasdiff/oasdiff@v1.39.0 breaking --fail-on ERR --err-ignore services/<svc>-service/oasdiff-ignore.txt "$TEMP/<svc>-base.yaml" contracts/openapi/<svc>.yaml
    ```
  - the branch scan: `"/c/Users/vsiss/AppData/Local/Microsoft/WinGet/Packages/Gitleaks.Gitleaks_Microsoft.Winget.Source_8wekyb3d8bbwe/gitleaks.exe" git --log-opts="origin/main..HEAD" --redact .` prints `no leaks found`.
- [ ] 8.2 Mark this task `- [x]`, `git add openspec/changes/eventing-end-to-end/tasks.md`, run the secret scan, and commit with message `docs(openspec): complete eventing-end-to-end tasks`. Push with `git push -u origin feat/eventing-end-to-end`. Open the pull request with `gh pr create --base main --head feat/eventing-end-to-end --title "feat: eventing end to end (roadmap step 4)" --body-file <file>`. Write the body file in the system temp directory (`$TEMP`), not in the repository. The body has:
  - `## Summary`:
    - payment-service `POST /payments`;
    - ledger-service `POST /ledger/postings` with service tokens;
    - outbox publish triggers;
    - notification-service sends the payment email within the caps;
    - reporting-service builds payments per day;
    - the end-to-end script and workflow;
    - ADR 0015.
  - `## Decisions`:
    - links to ADR 0015 and the OpenSpec change folder `openspec/changes/eventing-end-to-end/`;
    - the owner-approved `oasdiff-ignore.txt` files for the four contracts (former 501 stubs).
  - `## Checks`: the test counts from tasks 2.2, 3.2, 4.3 and 5.2, `[e2e] PASS`, `openspec validate`, oasdiff and gitleaks.
  - `## Owner actions before merging`:
    - generate the payment-service key pair;
    - set `SERVICE_TOKEN_PRIVATE_KEY` and `LEDGER_URL` on payment-service and `PAYMENT_SERVICE_PUBLIC_KEY` on ledger-service;
    - set the SMTP variables (Gmail app password) on notification-service.
  - `## Owner actions after merging`: set the hosted `endpoint_url` of the `notification` and `reporting` consumer groups, then check `/health` and one payment. Point to each service README.
  - the PR attribution line your harness provides, at the end.

  Then wait with `gh pr checks --watch --interval 30`. Do not merge. Verify: the `payment-service`, `ledger-service`, `notification-service`, `reporting-service`, `eventing-e2e` and `gitleaks` checks show `pass`. Report the full `gh pr checks` output.

## Workflow follow-up

- The owner completes the "before merging" actions, reviews and merges.
- After the owner's hosted check, archive the root change and the four service changes, syncing each delta spec into its own `openspec/specs/`.
