# fitlog

Personal Telegram assistant that pulls fitness data from **Whoop**, nutrition data from **FatSecret**, logs strength workouts, and publishes a random Markdown article from an **Obsidian** folder. Anyone can keep a personal workout journal and connect Apple Health in a private chat. WHOOP reports, nutrition and channel publishing are restricted to the owner’s Telegram ID. The server refreshes provider-backed dashboard data at startup and then on a configurable interval.

## Motion Lab

The dashboard includes a private tracker for wide-grip lat pulldowns, synchronized video, Kinetic anatomy and optional evidence-linked reports. [Setup, verification and deployment](docs/motion-lab.md)

## Stack

- Go 1.25.7+
- PostgreSQL 16 (`pgx/v5`, `goose` for migrations)
- `chi/v5` for the Whoop OAuth callback, healthcheck, and article pages
- Next.js App Router, TypeScript, Tailwind, TanStack Query/Table, Recharts,
  React Hook Form and Zod for the optional Control Center
- `telebot.v3` (long-polling)
- `golang.org/x/oauth2` for Whoop; handwritten HMAC-SHA1 signing for FatSecret
- `slog`, `caarlos0/env/v11`, `joho/godotenv`

## Quick start

```bash
cp .env.example .env
# Fill in WHOOP_*, FATSECRET_*, TELEGRAM_*, FITLOG_TOKEN_ENCRYPTION_KEY (32 random bytes, base64)
make docker-up
make migrate-up
make run
```

In Telegram, send `/start` to reveal your keyboard. From the owner account, press **Здоровье🫀** or **Питание 🥑**; when the provider is not connected yet, the bot responds with an OAuth authorization button. Both providers' delegated tokens are encrypted in PostgreSQL.

## MCP for ChatGPT / ChatGPT Work

Each Telegram user can connect a compatible MCP client to their own FitLog journal. Open **Профиль 👤 → Подключить MCP**, add the supplied URL as a Streamable HTTP server with OAuth, then enter the single-use code on FitLog's consent page within ten minutes. The 12 read tools cover workouts, plans, nutrition, sleep, recovery and body measurements. Use the profile's revoke button to disconnect all personal clients.

The endpoint supports PKCE, refresh tokens and dynamic client registration for native loopback callbacks and configured HTTPS callbacks. Existing owner connections can also use four opt-in write tools. Server setup requires HTTPS, the database migrations through 00017 and `FITLOG_MCP_ENABLED=true`. See the [MCP setup and tool reference](docs/mcp.md).

## FitLog Control Center

Open **Настройки → Доступ для тренера** at `/dashboard/settings#coach` to
share a read-only view of selected meals, completed sets, sleep, recovery
and activities. Choose a rolling window or the full calendar history. Each
link can expire automatically or remain active until it is
[revoked separately](docs/control-center.md#доступ-для-тренера).

The compact numeric summary at `/dashboard/summary` can be added to the iPhone
Home Screen or the Mac Dock from Safari. It opens as a standalone web app and
uses the existing dashboard login; no Apple Developer account is needed. See
[web app setup](docs/web-app.md). The Training page includes a minimal exercise
progress chart for 4 or 12 weeks.
For numeric Home Screen widgets, download the included Scriptable script and
create a widget-only key on the Summary page: [step-by-step setup](docs/scriptable.md).

The optional Control Center is a single-user web workspace at `/dashboard` for
training, recovery, sleep, nutrition, body measurements, correlations, plans,
and file imports. It reuses the Telegram workout tables instead of maintaining
a second training history. Recovery, sleep, nutrition, and body records are
persisted separately and can be entered manually or imported from CSV/JSON.
Body records support the main values from a gym InBody sheet: body water,
muscle/fat composition, visceral fat, BMR, score, phase angle, and five
segmental lean/fat measurements. The Body page compares each saved scan with
the previous one and keeps missing values as missing rather than zero.

The Body page also shows an approximate current body-fat estimate based on the latest
InBody and `NUTRITION_ESTIMATED_TDEE` minus logged calories. It uses complete local
dates after the scan through yesterday, independently of the chart filter, and
includes surplus days. At least 80% of days need calorie entries; small gaps use
the observed average and are labeled. The card highlights the central estimate and
the calculated change from the scan in percentage points. Its collapsed explanation
shows a sensitivity range using TDEE ±15%, food ±10% (±50% for gaps), and baseline
fat ±2 percentage points, with all extreme deviations aligned. These are model
assumptions, not a confidence interval; actual accuracy is unknown. The 7700 kcal/kg
shortcut assumes unchanged lean mass and recalculates the weight denominator; it does not replace an InBody
measurement. Missing TDEE, incomplete scans, and scans older than 366 full days
produce an explicit unavailable state. No estimate is stored as a measurement.

Set a long random `FITLOG_DASHBOARD_TOKEN` to enable the API. The owner defaults
to the first `TELEGRAM_ALLOWED_USER_IDS` entry; set
`FITLOG_DASHBOARD_OWNER_ID` only when a multi-entry allowlist needs another
owner. Leaving the token empty keeps existing bot-only deployments working and
returns `dashboard_disabled` from the protected API.

For local development:

```bash
make migrate-up
npm --prefix web ci
make run
# In a second terminal:
npm --prefix web run dev
```

Open `http://localhost:3000/dashboard`. The Next development server proxies
`/api/*` to `http://localhost:8080`; override that internal destination with
`FITLOG_API_INTERNAL_URL` when needed. Demo data is never loaded implicitly:

```bash
make demo-seed
```

An operator-only FatSecret history backfill is also available. It reads the
already encrypted delegated OAuth token, fetches monthly macro totals and daily
entries for fiber, and defaults to the latest 100 completed local days:

```bash
go run ./cmd/fitlog fatsecret-backfill --days 100 --dry-run
# Persistent API content requires separate FatSecret storage authorization:
go run ./cmd/fitlog fatsecret-backfill --days 100 --storage-authorized
```

Standard FatSecret API terms only permit most diary nutrients to be cached for
24 hours. Do not use the persistent mode without a separate storage entitlement;
import the user's own FatSecret CSV export through Data Imports instead.

WHOOP recovery and sleep can be backfilled independently from the already
encrypted OAuth token. The range includes the current local calendar day,
fetches paginated Cycle/Recovery/Sleep collections, and atomically upserts the
joined health rows without replacing manual/file imports:

```bash
go run ./cmd/fitlog whoop-backfill --days 250 --dry-run
go run ./cmd/fitlog whoop-backfill --days 250
```

The server also runs an automatic WHOOP refresh immediately at startup and
then every `FITLOG_PROVIDER_SYNC_INTERVAL` (default `1h`). Each cycle refreshes
today plus the previous `FITLOG_PROVIDER_SYNC_LOOKBACK_DAYS - 1` local days
(default: a three-day correction window), so late WHOOP scoring is picked up.
Set the interval to `0s` to disable the worker. Manual backfills remain useful
for the initial long history import.

WHOOP workouts are deliberately not converted into strength-training sessions,
because they do not contain FitLog's exercise/set prescription and actuals.

The same automatic cycle can refresh FatSecret, including the current partial
day, but only when `FATSECRET_STORAGE_AUTHORIZED=true`. It remains disabled by
default because standard FatSecret terms restrict persistent diary storage.
A failure or missing OAuth connection for one provider does not stop the other
provider or the bot. WHOOP report requests and the worker share a lock so a
rotating refresh token cannot be consumed concurrently.

The dashboard uses an HttpOnly signed session cookie. Mutating API calls also
require `X-Fitlog-Request: 1`; the web client adds it automatically.

See [Control Center operations and analytics](docs/control-center.md) for date
semantics, formulas, import mapping, security, production topology, and known
limitations.

## Configuration

| Variable                       | Required | Notes                                                                |
| ------------------------------ | -------- | -------------------------------------------------------------------- |
| `DATABASE_URL`                 | yes      | `postgres://user:pass@host:5432/db?sslmode=disable`                  |
| `FITLOG_TOKEN_ENCRYPTION_KEY`  | yes      | Base64-encoded 32-byte key for AES-GCM OAuth tokens at rest          |
| `WHOOP_CLIENT_ID` / `_SECRET`  | yes      | From Whoop developer console                                         |
| `WHOOP_REDIRECT_URI`           | yes      | Must match the registered callback (`/oauth/whoop/callback`)         |
| `FATSECRET_CONSUMER_KEY/SECRET`| yes      | OAuth 1.0 app credentials                                            |
| `FATSECRET_ACCESS_TOKEN/SECRET`| no       | Legacy fallback; leave blank to connect through Telegram            |
| `NUTRITION_ESTIMATED_TDEE`     | no       | Maintenance kcal/day used by the deficit report and post-InBody body-fat estimate |
| `TELEGRAM_BOT_TOKEN`           | yes      | From @BotFather                                                      |
| `TELEGRAM_ALLOWED_USER_IDS`    | yes      | Legacy Telegram ID list; first ID is the default owner                              |
| `TELEGRAM_WORKOUT_CHANNEL_IDS` | no       | Comma-separated publish-channel IDs; bot needs permission to post    |
| `TELEGRAM_WORKOUT_CHANNEL_ID`  | no       | Legacy single channel ID; combined with the plural setting           |
| `FITLOG_DASHBOARD_TOKEN`       | no       | Long random secret; enables authenticated Control Center API         |
| `FITLOG_DASHBOARD_OWNER_ID`    | no       | Owner override; defaults to first allowed Telegram user              |
| `FITLOG_PROVIDER_SYNC_INTERVAL`| no       | Automatic refresh interval; default `1h`, `0s` disables it           |
| `FITLOG_PROVIDER_SYNC_LOOKBACK_DAYS` | no | Correction window including today; default `3`                      |
| `FATSECRET_STORAGE_AUTHORIZED` | no       | Enables automatic persistent FatSecret sync; default `false`         |
| `HTTP_ADDR`                    | no       | Default `:8080`. Serves OAuth callbacks + DB-aware `/healthz`.       |
| `TZ_LOCATION`                  | no       | Default `Europe/Moscow`. Used for "today"/"yesterday" boundaries.    |
| `LOG_LEVEL`                    | no       | `debug` / `info` / `warn` / `error`. Default `info`.                 |
| `OBSIDIAN_ARTICLES_PATH`       | no       | Folder containing publishable `.md` files; read recursively          |
| `PUBLIC_BASE_URL`              | no       | Public origin for Apple Health and article links; falls back to Whoop redirect origin |

## Telegram weight advice

In the owner's private chat, open **Тренировка 🏋️ → Подобрать веса на сегодня** and choose a workout, or open **Ещё действия → Подобрать веса на сегодня** during an active session. FitLog sends a separate message with one working weight, a set count and an exact rep target for each exercise. In an active session it shows the remaining sets. Pound stacks include the pin label and approximate kilograms. Connecting the owner’s ChatGPT plan lets the model also consider recent sleep, recovery and nutrition. If ChatGPT is unavailable, the bot shows the journal’s progression calculation. See [account setup and deployment](docs/weight-adviser.md).

## Telegram UI

In a private chat, anyone can import a program, log workouts, view their own history
and export it. **Профиль 👤** (or `/profile`) shows the Telegram name, finished
workout count and latest workout. New users start with an empty history.
WHOOP, FatSecret, articles and channel publishing are
available only to the configured dashboard owner. Group chats are ignored.

| Action | Result |
| ------ | ------ |
| `Здоровье🫀` | Yesterday's completed Whoop sleep, recovery, strain, and workouts |
| `Питание 🥑` | Yesterday's completed FatSecret meal groups and macros |
| `Статья 📖` | A random Obsidian article as a styled HTML page |
| `Тренировка 🏋️` | One-message workout card, program import, and workout history |
| `/health_summary` | Whoop and FatSecret summary for the previous 30 completed days |
| `/nutrition_analysis` | Average intake, deficit, protein, and calculated weekly weight change for 14 completed days |
| `/info YYYY-MM-DD` | Whoop and FatSecret report for a selected calendar day |
| `/connect_fatsecret` | Authorize or replace the connected FatSecret account |
| `/import_program` | Import a versioned strength program from YAML text or a file |

The provider modules expose the same application pipeline: `Fetch → Transform → Format`. Telegram handlers only select a request and deliver the formatted result.

### Apple Health on iPhone

Open **Профиль 👤 → Подключить Apple Health** in the private bot chat, or use **Настройки → Источники данных → Apple Health** in the owner dashboard. Confirm which data FitLog will store, then download the signed shortcut. In Shortcuts, paste the personal sync key, confirm the FitLog address and run the shortcut once to choose the Health permissions. For daily uploads, create a Time of Day personal automation with **Run Immediately** on the iPhone.

Each run sends the latest available resting heart rate and respiratory rate from the past 30 days, using each measurement’s local date. Opening the profile shows the last upload and the date of each value. A fresh setup link lets the user replace the phone key or disconnect. The link expires in 15 minutes. Reopening the profile issues a fresh link.

## Strength workouts

Workout programs contain ordered workout days. In Telegram, **Начать тренировку**
first selects a program, then one of its workouts; **Программы** uses the same
hierarchy for editing. Creating or updating a program through YAML uses
`program.name` for the program and `workouts` for its days. In the Control Center,
create a program and add its workouts on the Programs page; when creating a
session, select its program before selecting a workout. Switching programs clears
the previous workout selection. Existing sessions retain their snapshots.

Training history can be downloaded as CSV or JSON. In the Control Center,
open **Тренировки → Экспорт** and choose the current date range or all time;
the current training filters apply across every page. In Telegram, open
**Тренировка 🏋️ → История → Экспорт тренировок → CSV / JSON** to receive all your sessions
as a document in your private chat. Both use the same export, including warm-up
and drop sets, bodyweight, RIR, and notes; JSON also includes planned values.

Press **Тренировка 🏋️** to open a single control message. Inline buttons edit that message in place instead of sending a new card after every action. When the card asks for a set, send one of these forms:

```text
12Р 40КГ
12Р -
```

The first form records external weight; the dash records bodyweight. Letter case, decimal comma/dot, and the common hyphen/dash characters are normalized. The temporary input message is deleted after it is processed. Every active workout explicitly offers **Рабочий подход** and **Разминка**. A warm-up is saved immediately without RIR; an ordinary set is saved only after the required RIR button is selected. After the first ordinary set, sending only a repetition count reuses that exercise's latest actual weight in the current workout. The first ordinary set still requires the full form so the bot never invents a weight. There are no recommendation or predefined-set steps in the workout card. Only the explicit **Завершить упражнение** action advances the workout, and the card can move any later unfinished exercise before the current one without losing sets or notes.

Before recording any sets for the current exercise, **Заменить упражнение** lets you choose another exercise from your catalog for this workout only. The program and previous workouts remain unchanged. Replacement clears the old exercise's prescription, recommendations, warm-up and untouched planned sets; enter the replacement's weights and repetitions manually. Recorded sets cannot be reassigned through this action.

Sessions snapshot the active program revision and configuration so editing or re-importing a program cannot rewrite an already-started session. Workout entry itself records the explicitly selected set type and the actual weight, repetitions, RIR, completion time, and rest state.

Reopening an exercise preserves its existing sets and note. The active card also shows the same exercise's sets from the most recent earlier completed workout. Active and completed workouts can be deleted after an explicit confirmation; deleting a published workout removes its channel message first. If Telegram refuses to remove the post, a separate confirmation can delete only the Fitlog record and leave the channel untouched. Active state and the control-message ID are stored in PostgreSQL, so a workout can resume after an app restart.

### Versioned YAML programs

Use `/import_program`, then send a `.yaml` / `.yml` file, plain YAML, or a fenced YAML code block. The import is fully validated and previewed before it creates a new revision. Stable workout IDs survive display-name changes. The active revision supplies new sessions; historical sessions retain their original revision and snapshot.

```yaml
version: 1

program:
  name: "Test Program"
  description: "Three strength days"
  days_per_week: 3

defaults:
  target_rir: 2
  rest_between_sets: 120s
  rest_between_exercises: 180s

workouts:
  - id: bench_day
    name: "Bench Day"
    exercises:
      - exercise: "Жим штанги лёжа"
        warmup:
          - weight: bar
            reps: 10
          - weight: 40kg
            reps: 6
        sets: 3
        reps: 8-12
        starting_weight: 60kg
        weight_step: 2.5kg
        rest: 180s
        after: 180s
        progression: double
```

Version 1 plan fields remain validated and stored with the program revision. They are not shown as recommendations or used to predefine the next set in the Telegram workout card; set type and actual values are entered explicitly during the workout.

Legacy programs can still be imported from a UTF-8 TXT file. A blank line separates programs, the first line of each block is the program name, and the remaining lines are ordered exercises:

```text
Понедельник
Тяга вертикального блока
Жим гантелей лёжа

Вторник
Подтягивания
Отжимания
```

CSV imports accept comma or semicolon delimiters and optional English or Russian headers:

```csv
program,exercise
Понедельник,Тяга вертикального блока
Понедельник,Жим гантелей лёжа
Вторник,Подтягивания
```

The bot shows a preview before saving. An imported program replaces an existing program with the same name; programs absent from the file remain untouched. Running sessions hold an exercise-name snapshot, so replacing a program never rewrites workout history. A saved program can also be opened and one exercise replaced with a new or existing catalog exercise. That editor asks whether to change only the program or also matching completed workouts and their channel publications. Completed workouts remain clickable in history and can be reopened for correction. When an edited published workout is completed again, Fitlog updates the existing channel post instead of creating another one. If `TELEGRAM_WORKOUT_CHANNEL_IDS` (or the legacy singular setting) is configured, **Publish** opens a channel picker and sends the formatted result to the selected destination. Telegram bots cannot enumerate all channels automatically, so each available channel must be present in configuration and the bot must be allowed to post there.

## Obsidian articles

Point `OBSIDIAN_ARTICLES_PATH` directly at the folder whose Markdown notes may be public. Nested folders are supported; hidden directories, symlinks, and non-Markdown files are ignored. A note participates in random selection only when its YAML frontmatter explicitly contains `publish: true`; `publish: false`, a missing field, or an invalid value keeps it private. This makes publication opt-in and lets the vault own the filtering policy without a fitlog redeploy. YAML frontmatter is removed, `title` and the first H1 are recognised, and common Markdown/Obsidian constructs receive lightweight HTML formatting.

An `obsidian-git` vault can live next to fitlog and sync independently. For example:

```env
OBSIDIAN_ARTICLES_PATH=/home/fitlog-user/my-vault/Public
PUBLIC_BASE_URL=https://fitlog.example.com
```

Docker Compose mounts this host path at `/vault` read-only. The Caddy route already forwarding the fitlog origin to `app:8080` also serves `/articles/...`; no Telegraph account or additional service is required.

Article URLs contain an opaque AES-GCM token with a fresh random nonce and a protected expiry timestamp, rather than a filename or an encoded vault path. There is no separate setting for this: fitlog derives an isolated article-link key from `FITLOG_TOKEN_ENCRYPTION_KEY`. Tokens cannot be enumerated or modified in practice, expire exactly seven days after issue, and remain usable by anyone who receives the complete URL until then. Rotating `FITLOG_TOKEN_ENCRYPTION_KEY` immediately invalidates all issued article links.

## Troubleshooting

- **Whoop `invalid_client`** — client credentials must go in the request body, not the `Authorization` header. The code uses `oauth2.AuthStyleInParams`; do not change this.
- **Whoop refresh token rotates on every refresh.** It is persisted by `OAuthProvider` → `persistingTokenSource` → `oauth_tokens`. If you copy a refresh token by hand, the next refresh invalidates the old one.
- **FatSecret 401 / signature errors** — all OAuth params must be sent in the form body (not header, not query), and base-string encoding must use full RFC 3986 percent-encoding (`%20` for space, etc.), not `url.QueryEscape`.
- **FatSecret credentials changed or became invalid** — use `/connect_fatsecret`; a successful authorization stored in DB overrides the optional legacy credentials.
- **FatSecret region-locked** — the platform endpoint blocks requests from some regions; you may need a VPN on the host running the bot.
- **`dghubble/oauth1` does not work with FatSecret.** Don't reintroduce it.

## Layout

```
cmd/fitlog/             entrypoint
internal/domain/        provider DTOs (Sleep, Recovery, Cycle, Workout, MealEntry, ...)
internal/training/      manual workout parsing, state, use case, and formatting
internal/whoop/         OAuth2 + REST client + Fetch/Transform/Format reports
internal/fatsecret/     OAuth1 signer + REST client + Fetch/Transform/Format reports
internal/obsidian/      read-only vault scanner + Markdown-to-HTML article publisher
internal/auth/          AES-GCM crypto + token store
internal/storage/       pgx pool + repositories
internal/reportfmt/     shared MarkdownV2 presentation helpers
internal/bot/           thin Telegram delivery adapter and three-button menu
internal/server/        HTTP router for OAuth, healthcheck, and articles
internal/controlcenter/ Control Center API, analytics, imports, and demo seed
internal/config/        env loading
internal/observability/ slog setup
migrations/             goose SQL migrations
deployments/            Dockerfile + docker-compose.yml
web/                    Next.js Control Center
docs/                   Operator and developer documentation
```
