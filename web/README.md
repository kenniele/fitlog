# FitLog Control Center

Next.js App Router frontend for the private FitLog dashboard. The application is responsive, with graphite dark and off-white light themes, and uses the existing Go Control Center API without fixture metrics or simulated integrations.

## Local development

Use Node.js 22 and npm. Start the FitLog API on port `8080`, then run:

```bash
cd web
npm ci
npm run dev
```

Open `http://localhost:3000/dashboard/login`. The login value is the static access secret configured by the operator as `FITLOG_DASHBOARD_TOKEN`; it is not a one-time Telegram token.

In development, Next rewrites `/api/:path*` to the backend origin from `FITLOG_API_INTERNAL_URL`. The default is `http://localhost:8080`, so `/api/v1/...` reaches `http://localhost:8080/api/v1/...`.

```bash
FITLOG_API_INTERNAL_URL=http://127.0.0.1:8080 npm run dev
```

Production requests remain same-origin. Route `/api/*` to the Go API at the reverse proxy, or keep the Next rewrite pointed at an internal API origin. `next.config.ts` enables `output: "standalone"`.

## Verification

```bash
npm run typecheck
npm run lint
npm test
npm run build
npm start
```

The test suite covers missing-value formatting, API error/empty states, date-range URL switching, Zod form validation, leap years, calendar keyboard navigation, InBody measurement comparison, and partial month-review failures.

## Routes

- `/dashboard` — overview and period comparison
- `/dashboard/training` and `/dashboard/training/sessions/[id]`
- `/dashboard/motion-lab` — private video analysis, Kinetic reference and reconstruction
- `/dashboard/recovery`, `/dashboard/nutrition`, `/dashboard/body`
- `/dashboard/analytics`, `/dashboard/plans`, `/dashboard/imports`, `/dashboard/settings`
- `/dashboard/login`
- `/coach` — read-only report with a rolling window or full calendar history, opened with a revocable link from `/dashboard/settings#coach`. The owner can set an expiry or leave the link active until revocation.

The shared shell keeps `range`, `from`, `to`, and optional `compare=1` in the URL. Filters are part of TanStack Query keys and API requests. `Cmd/Ctrl+K` opens navigation/actions, and quick-add actions open real API-backed forms.

## API assumptions used by the UI

- Successful JSON responses use `{ "data": ... }`; errors use `{ "error": { "code", "message", "fields"? } }`.
- Lists use `data: { items, total, page, page_size }`; the UI requests no more than the backend maximum of 100 rows.
- Unsafe requests send `X-Fitlog-Request: 1`. Authentication uses `POST`, `GET`, and `DELETE /api/v1/auth/session` and a signed HttpOnly cookie.
- Record edits use `PUT /api/v1/{resource}/{id}`; deletes require an explicit confirmation dialog.
- Overview `today` is a flat `DailyPoint`. `summary` contains training scalars plus recovery/nutrition/body `MetricSummary` objects. `comparison` is expected as `{ range, summary }`.
- Training analytics returns `{ summary, daily, weekly }`; daily volume is `training_volume_kg`, while `estimated_1rm` is meaningful only with an exercise filter.
- Recovery, nutrition, and body analytics return `{ summary, daily }`. Body daily points already carry `weight_7d_average`; sparse data is never extrapolated.
- Import preview and execute are stateless JSON requests with `{ data_type, filename, format, content, mapping, source }`. WHOOP and FatSecret are file adapters only. Stable duplicates are skipped by the backend.
- Source labels display `Подключён` only when the API explicitly returns `connected: true`; no sync or disconnect endpoint is assumed.
- Correlations provide `coefficient`, `sample_size`, `period`, `definition`, and `insufficient_sample`. The UI always states that correlation is non-causal.
- Plan exercises send both between-set `rest_seconds` and `rest_after_exercise_seconds`.
- Delete-all uses the exact phrase `DELETE MY DATA`; the delete endpoint clears the auth cookie before the UI navigates to login.

Optional or `null` fields are rendered as “Без данных”. If the backend adds exercise-history comparison to session detail, it can replace the current honest “not returned by detail API” note.

## Control Center presentation

The overview is a continuous sequence: today, yearly history, InBody, training, nutrition, month review, and period trends. Its historical URL range applies to the final trends section; the year browser, measurement selection, and calendar month have independent controls.

- `app/globals.css` defines theme, typography, heatmap, spacing, and motion tokens. Reduced-motion preferences disable transitions and entrance motion.
- `CalendarGrid` is shared by year history and existing detailed calendars. It distinguishes recorded zero, missing history, and future dates; arrow keys navigate without hundreds of tab stops. Phones scroll within the calendar and open day details as a sheet.
- The InBody SVG is a fixed measurement-navigation diagram. It does not model the user's physique. The timeline and comparison selectors use actual stored measurements, including partial segment data.
- Monthly totals cover recorded values; averages divide by recorded days, with coverage shown beside each metric. Average comparisons require at least seven observations and 70% coverage in both months. Workout totals compare only complete calendar months.
- Domain requests render independently. Month-review queries start near the viewport. No production fixtures, new backend contracts, or visualization dependencies are introduced.

## Everyday entry flows

Training, recovery, nutrition and body pages open on the journal; the “Динамика” view keeps charts separate. Each section handles its own loading and errors. On phones, journal rows become readable records with actions beside the date. “Добавить” opens record types directly, including sleep.

Editors confirm discarding unsaved changes, warn before unloading the page, and prevent dismissal or further edits during a save. This is dismissal protection, not persistent offline drafts. Sleep inputs display hours/minutes while preserving the API's seconds contract; recovery thresholds use numeric controls. Integration metadata and optional measurements retain their existing contracts.
