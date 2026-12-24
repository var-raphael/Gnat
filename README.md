<p align="center">
  <img src="assets/gnat-banner.svg" width="100%" alt="Gnat: small, quiet, everywhere. Self-hosted analytics in a single Go binary." />
</p>

<p align="center">
  <a href="https://github.com/var-raphael/gnat/releases/latest"><img src="https://img.shields.io/github/v/release/var-raphael/gnat?color=2dd4bf" alt="Latest release" /></a>
  <a href="https://github.com/var-raphael/gnat/actions/workflows/ci.yml"><img src="https://github.com/var-raphael/gnat/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <img src="https://img.shields.io/github/go-mod/go-version/var-raphael/gnat" alt="Go version" />
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-blue" alt="License: AGPL-3.0" /></a>
</p>

<p align="center">
  Small, quiet, everywhere. Self-hosted analytics without the bloat.
</p>

<p align="center">
  <a href="#usage">Usage</a> ·
  <a href="#features">Features</a> ·
  <a href="#tracking-bots-and-ai">Bots and AI</a> ·
  <a href="#why-gnat">Why Gnat</a> ·
  <a href="#configuration">Configuration</a> ·
  <a href="#roadmap">Roadmap</a> ·
  <a href="#license">License</a>
</p>

---

Gnat is a single Go binary for self-hosted web analytics. No Docker, no multi-service stack, no per-language SDKs.

## Why Gnat

Existing self-hosted tools force a tradeoff. Gnat aims for analytical depth in a single binary, plus an MCP layer for querying analytics via AI agents.

One Gnat can track several sites: list them in `GNAT_SITES` and switch between them from the menu at the top of the dashboard. Each site keeps its own stats, funnels and bot data. Features that only make sense once a team is involved (SSO, audit logs) are tracked separately on the roadmap rather than bolted onto the core tool.

## Usage

### Step 1: Get the binary

Pick one.

**Option A: Download a release (fastest, no Go toolchain needed)**

Grab the archive for your platform from the [Releases page](https://github.com/var-raphael/Gnat/releases), then extract it:

```bash
tar xzf gnat-vX.Y.Z-linux-amd64.tar.gz
cd gnat-vX.Y.Z-linux-amd64
chmod +x gnat
```

Windows users can extract the `.zip` instead, `chmod` is not needed there. Each archive includes the `gnat` binary itself plus `README.md` and `LICENSE`, nothing else to install.

**Option B: Build from source**

Requires Go 1.26 or newer.

```bash
git clone https://github.com/var-raphael/gnat.git
cd gnat
go build -o gnat ./cmd/gnat
```

Either path produces the same single `gnat` binary. The dashboard's HTML, CSS, and JS are compiled directly into it, so nothing else needs to sit next to it on disk.

### Step 2: Configure it

Gnat is configured entirely through environment variables, no config file. Create a `.env` file next to the binary, it is loaded automatically on startup:

```bash
# --- Database: SQLite is the default and needs no settings at all ---
# GNAT_DB_PATH=./analytics.db

# --- To use Postgres instead, set only this line and nothing else ---
# GNAT_DB_URL=postgres://user:pass@host/db?sslmode=require

# --- Required secrets, generate your own random values for these ---
GNAT_API_KEY=generate-a-random-secret-here
GNAT_DASHBOARD_PASSWORD=another-random-secret

# --- The sites this instance tracks, separated by commas. These are the
# domains of the sites sending events (e.g. your portfolio, your app),
# not the domain gnat itself is hosted on. Events from any other
# domain are ignored. The first site listed is the default. ---
GNAT_SITES=example.com

# --- Where gnat itself is reachable. Used for links the dashboard
# generates. This is gnat's own domain, separate from GNAT_SITES
# above, they are often different hosts (e.g. gnat runs on
# gnat.onrender.com while GNAT_SITES is your-portfolio.com). ---
GNAT_PUBLIC_URL=http://localhost:8080

# --- Optional, default shown ---
GNAT_BIND_PORT=8080
```

`GNAT_BIND_PORT` can usually be left out entirely. Gnat also reads the platform-standard `PORT` variable if it is set, which most hosts (Render, Heroku, Railway) inject automatically, so it binds to the right port with no extra configuration on those platforms.

See the [Configuration](#configuration) section below for every available variable, including Postgres and MySQL setup.

### Step 3: Run it

```bash
./gnat
```

You should see a line like:

```
gnat starting on :8080 (db: sqlite, sites: [example.com])
```

Visit `http://localhost:8080` (or your `GNAT_PUBLIC_URL`), it redirects straight to `/dashboard`. Log in with `GNAT_DASHBOARD_PASSWORD`.

### Step 4: Add the tracker to your site

Add one script tag before the closing `</body>` on any page you want tracked, using the same `GNAT_API_KEY` from your `.env`:

```html
<script
  src="https://your-gnat-domain.com/tracker.js"
  data-site-key="your-GNAT_API_KEY-here"
></script>
```

For a Next.js site using `next/script`:

```tsx
<Script
  src="https://your-gnat-domain.com/tracker.js"
  data-site-key="your-GNAT_API_KEY-here"
  strategy="afterInteractive"
/>
```

That is the entire integration. Pageviews are sent automatically. To track custom events (button clicks, signups, whatever matters to you), call `window.gnat.track(eventName, properties)` from anywhere on the page after the script has loaded:

```js
window.gnat.track("signup_completed", { plan: "pro" });
```

The tracker also measures how long each full page load takes and reports visits to pages that don't exist; both show up on the dashboard's Health tab. Load time is measured in the visitor's browser, from the start of navigation to the end of the load event, for full page loads only (in-app navigation in a single-page app isn't timed). A 404 is reported automatically when the browser exposes the page's HTTP status. If your 404 page is drawn in the browser by a single-page app (the server answered 200), call `window.gnat.notFound()` from it:

```js
window.gnat.notFound();
```

The site sending events must match `GNAT_SITES` on the server exactly, or ingestion is silently rejected.

### Step 5: Check the dashboard

Back on `/dashboard`, Top Pages, Custom Events, and Live Visitors should reflect what you just sent within a few seconds. Referrer and country data depend on real distinct visitors and real navigation, they will look empty during local/manual testing and fill in once real traffic arrives.

## Features

- **Single Go binary, no CGO required.** One executable, no runtime dependencies to install alongside it.
- **SQLite, Postgres, or MySQL, your choice.** Pick the backend that fits how you already run infrastructure.
- **Raw HTTP ingestion, no SDKs needed.** Any backend language can send events with a plain JSON POST.
- **Funnels, cohorts, retention curves, and auto-discovered path analysis.** The analytical depth that most single-binary tools skip.
- **Bots and AI tracking.** See which AI crawlers and assistants read your pages, kept separate from your visitor numbers.
- **One filter for everything.** Slice by page, country, referrer, device, browser, OS, custom event or bot.
- **Built-in MCP server.** AI agents and assistants can query your analytics directly, no separate export or import step.
- **CSV, JSON, and raw SQL export.** It is your data, in a format you can actually use elsewhere.

## Tracking bots and AI

Crawlers such as GPTBot and ClaudeBot usually don't run JavaScript, so `tracker.js` never sees them. To count them, your site's server reports requests to Gnat.

1. Set `GNAT_SERVER_KEY` on Gnat (16+ characters, different from `GNAT_API_KEY`).
2. On your site's server, set the same `GNAT_SERVER_KEY`, plus `GNAT_URL` pointing at your Gnat instance.
3. Report each page request. For Next.js, add `middleware.ts` to the project root, or to `src/` if your app lives there (Next.js 16 prefers the name `proxy.ts`, exporting `proxy`):

```ts
import { NextResponse, type NextRequest, type NextFetchEvent } from "next/server";

export function middleware(req: NextRequest, event: NextFetchEvent) {
  const url = process.env.GNAT_URL;
  const key = process.env.GNAT_SERVER_KEY;

  if (url && key) {
    event.waitUntil(
      fetch(`${url.replace(/\/$/, "")}/api/server-event`, {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-Server-Key": key },
        body: JSON.stringify({
          host: req.nextUrl.hostname,
          path: req.nextUrl.pathname,
          user_agent: req.headers.get("user-agent") ?? "",
          ip: req.headers.get("x-forwarded-for")?.split(",")[0].trim() ?? "",
          referrer: req.headers.get("referer") ?? "",
        }),
      }).catch(() => {})
    );
  }

  return NextResponse.next();
}

export const config = {
  matcher: ["/((?!_next/|favicon.ico|.*\\.(?:png|jpg|jpeg|gif|svg|webp|ico|css|js|woff2?)$).*)"],
};
```

Any other backend can do the same with a POST. `host`, `path` and `user_agent` are required, and `host` must be listed in `GNAT_SITES`:

```bash
curl https://your-gnat-domain.com/api/server-event \
  -H "X-Server-Key: your-GNAT_SERVER_KEY" \
  -d '{"host":"example.com","path":"/","user_agent":"GPTBot"}'
```

A reply of `"bot":true` means the hit was stored. Requests that don't look like bots are discarded, since the tracker already counts people.

### Impostor check

Anyone can send `GPTBot` as a user agent. Gnat downloads the IP ranges published by OpenAI, Anthropic, Perplexity and Mistral once a day, and marks a hit **Impostor** when its address isn't on the list. Impostors are left out of AI counts. Bots without a published list, and hits with no IP, are taken at their word.

### What you see

- **AI Visits Today** on the Overview tab counts requests from AI crawlers and assistants.
- **Bots & AI** lists each bot, what it requested and where from. Pick bots under **+ Filter**; the Page and Country filters apply there too.
- The site shown next to a bot (such as `claude.ai`) is worked out from its name. Crawlers don't send a referrer.
- Some AI tools browse with an ordinary browser user agent. These count as normal visitors, or show under Suspected Visitors if they behave like scripts.

Bot and AI logos load from the [lobe-icons](https://github.com/lobehub/lobe-icons) CDN.

## MCP tools

The built-in MCP server lets AI agents query your analytics. Generate a token and copy the connection details from the dashboard's **MCP** tab.

| Tool | What it returns |
|---|---|
| `list_sites` | The sites this instance tracks |
| `get_traffic_overview` | Summary numbers, daily pageviews, top pages, referrers, traffic sources, countries, devices, browsers, OS and outbound links |
| `get_filtered_stats` | Traffic narrowed by page, country, referrer, device, browser, OS or custom event |
| `get_bot_traffic` | Crawlers and AI assistants, what they read, and visitors that behave like scripts. Filters by bot, country or page |
| `get_custom_events` | Custom events with counts and property breakdowns |
| `get_funnels` | Saved funnels with each step's count |
| `get_retention` | The visitor retention curve |
| `get_live_visitors` | Who is on the site right now |
| `get_site_health` | Page load times, slow pages and 404s |

Every tool except `list_sites` takes an optional `site`. Date-range tools default to the last 7 days.

## Configuration

Every setting is an environment variable. There is no YAML or JSON config file, secrets and settings live in one place rather than split across a file and overrides.

| Variable | Default | Notes |
|---|---|---|
| `GNAT_BIND_PORT` | `8080` | Port the HTTP server listens on. `PORT` is checked first if set, so most PaaS hosts need no port configuration at all |
| `GNAT_PUBLIC_URL` | `http://localhost:8080` | The domain gnat itself is reachable at, used for links generated by the dashboard. Separate from `GNAT_SITES` |
| `GNAT_DB_DRIVER` | `sqlite` | `sqlite`, `postgres`, or `mysql`. Switches to `postgres` on its own when `GNAT_DB_URL` is set |
| `GNAT_DB_URL` | none | Postgres connection string, e.g. `postgres://user:pass@host/db?sslmode=require`. Replaces the `GNAT_DB_HOST`, `_PORT`, `_USER`, `_PASSWORD`, `_NAME` and `_SSLMODE` variables when set |
| `GNAT_DB_PATH` | `./analytics.db` | SQLite only |
| `GNAT_DB_HOST` | none | Postgres/MySQL only |
| `GNAT_DB_PORT` | driver default | Postgres/MySQL only |
| `GNAT_DB_USER` | none | Postgres/MySQL only |
| `GNAT_DB_PASSWORD` | none | Postgres/MySQL only |
| `GNAT_DB_NAME` | none | Postgres/MySQL only |
| `GNAT_DB_SSLMODE` | `disable` | Postgres only |
| `GNAT_DB_MAX_CONNS` | none | Caps how many database connections Gnat keeps open. Useful on hosted Postgres with a low connection limit, such as a small Neon compute |
| `GNAT_API_KEY` | required | Authorizes writes to `/api/event`, also the `data-site-key` value the tracker script uses |
| `GNAT_AUTO_UPDATE` | `false` | How Gnat reacts to new releases. `false` only shows a notice in the dashboard. `true` installs each new release by itself and restarts. A version such as `v1.2.3` pins Gnat to exactly that version: it upgrades or downgrades to reach it, and only shows a notice about anything newer. See [Updating](#updating) |
| `GNAT_SERVER_KEY` | none | Optional secret (16+ characters, different from `GNAT_API_KEY`) that enables `/api/server-event`, which your own server calls to report crawler requests. Never put it in a browser |
| `GNAT_SLOW_PAGE_SECONDS` | `5` | Page loads slower than this many seconds are flagged on the Health tab. Between `0.5` and `120`. Anyone using the dashboard can try another value from the Health tab without changing this; it's remembered in their browser |
| `GNAT_IP_HEADER` | auto | Where the visitor IP comes from. Auto trusts `CF-Connecting-IP`, then `True-Client-IP`, then the last `X-Forwarded-For` entry. Set `remote` if Gnat is exposed directly to the internet, or a header name your proxy always overwrites |
| `GNAT_DASHBOARD_PASSWORD` | required | Gates the dashboard and all `/api/stats` and `/api/export` endpoints |
| `GNAT_SITES` | required | The domains this instance tracks, comma-separated (`example.com,blog.example.com`). Names are matched in lower case against the `Origin` of incoming events. The first one is the dashboard's default. Removing a site from the list stops it accepting events and hides it from the dashboard, but keeps its data; listing it again brings everything back |

### Choosing a database

Pick one. You never need to set `GNAT_DB_DRIVER` for SQLite or Postgres.

| I want | Set | Notes |
|---|---|---|
| SQLite | nothing | The default. Data is stored in `./analytics.db`, change it with `GNAT_DB_PATH` |
| Postgres | `GNAT_DB_URL` | Gnat switches to Postgres on its own |
| MySQL | `GNAT_DB_DRIVER=mysql`, plus `GNAT_DB_HOST`, `GNAT_DB_USER`, `GNAT_DB_PASSWORD` and `GNAT_DB_NAME` | |

#### Postgres with a connection string

```bash
GNAT_DB_URL=postgres://user:pass@host/db?sslmode=require
```

- Both `postgres://` and `postgresql://` work, and options such as `sslmode` are passed to the driver as written.
- If you also set `GNAT_DB_DRIVER`, it must be `postgres`. Leave a leftover `GNAT_DB_DRIVER=sqlite` line out of your `.env`, or Gnat will use SQLite and ignore the URL.
- The URL takes priority over the separate `GNAT_DB_HOST`, `GNAT_DB_USER` and similar variables, which still work when no URL is set.
- Special characters in the password (`@`, `/`, `#`, `%`) must be percent-encoded, for example `@` becomes `%40`.
- A malformed URL stops startup with an error that does not print the URL, so the password stays out of your logs.
- Gnat does not read `DATABASE_URL`, so a platform that injects it never changes your database by surprise.

#### Hosted Postgres such as Neon

Use the direct connection string, the one without `-pooler` in the host name. Gnat creates its tables on startup, which needs a direct connection. On a small plan, also set `GNAT_DB_MAX_CONNS=20` so Gnat never uses up your connection limit.

`GNAT_API_KEY` protects the ingest endpoint only. `GNAT_DASHBOARD_PASSWORD` protects everything else, including reads. They are deliberately independent so rotating one never affects the other.

### Sending events without the tracker script

Any backend can POST directly to `/api/event` instead of using `tracker.js`, useful for server-side events or non-browser clients:

```bash
curl -X POST http://localhost:8080/api/event \
  -H "Content-Type: application/json" \
  -H "X-API-Key: generate-a-random-secret-here" \
  -H "Origin: https://example.com" \
  -d '{
    "event_name": "pageview",
    "distinct_id": "some-stable-visitor-id",
    "properties": { "referrer": "https://google.com" }
  }'
```

The `Origin` header must match `GNAT_SITES` exactly, or the event is silently dropped. This is the same allowlist check the tracker script relies on, meant to prevent random third parties from writing events even if they obtain the ingest key.

## Architecture

Everything runs in one process:

- HTTP server and event ingestion
- Storage via GORM, swappable between SQLite, Postgres, and MySQL through a small dialect layer that isolates the handful of SQL fragments that actually differ per engine
- Query API that powers both the embedded dashboard and any custom UI you build against it
- Embedded dashboard, served as static files straight out of the Go binary
- Background jobs for path precomputation
- MCP server for AI agent access, authenticated by its own token, independent of dashboard sessions

## Roadmap

Nothing below exists yet. Listed here so it is clear what is planned versus what is already in the binary today.

- **SSO and team access control.** Real accounts and roles, instead of one shared password for everyone.
- **Managed hosting.** For anyone who wants Gnat without running and maintaining the binary themselves.
- **Audit logs.** A record of who exported data and who changed configuration, once more than one person has access.
- **Postgres and full multi-driver test coverage in CI**, alongside the SQLite and MySQL paths already covered.

## Updating

Gnat checks GitHub for a new release shortly after it starts and every six hours after that. When one exists, the dashboard shows a notice above the tabs with a link to download it.

`GNAT_AUTO_UPDATE` decides what happens next:

- `false` (the default): only the notice.
- `true`: Gnat downloads the new release, checks its SHA-256 against the release's `checksums.txt`, swaps its own binary, and restarts into it. The old binary stays next to it as `gnat.old`, so a bad release can be rolled back by renaming it back.
- `v1.2.3`: pinned. Gnat moves to exactly that version, upgrading or downgrading, and stays there. It still shows a notice when something newer exists.

Things to know:

- Self-update replaces the binary on disk, so Gnat needs write access to its own folder. On Windows it installs the new binary and asks you to restart it.
- In Docker, Render and similar hosts the file system is rebuilt on every deploy, so a self-installed update is lost on the next redeploy. Update the image or the deploy instead and use the notice.
- Builds made with `go run` or `go build` report `dev` and never check for updates. Android (Termux) builds show the notice but must be updated by hand.
- Going back to an older version does not undo database changes a newer version made. Gnat only ever adds tables and columns, so older versions keep working, but they won't use the newer data.

## Contributing

Bug reports, ideas and pull requests are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) first, and report security issues as described in [SECURITY.md](SECURITY.md).

## License

Gnat is licensed under the GNU Affero General Public License v3.0, AGPLv3. See [`LICENSE`](LICENSE) for the full text.

In short: you are free to self-host, modify, and use Gnat for any purpose, including commercially, inside your own organization. If you run a modified version of Gnat as a network service that other people use, you are required to make your modified source available to them under the same license. This is the same license Plausible uses, and it exists to keep the project genuinely open while preventing silent, uncredited SaaS resale of the exact same code.

## Contact

Found a bug, or want to report an issue? Open a GitHub issue, or reach out directly.

- Portfolio: [var-raphael.vercel.app](https://var-raphael.vercel.app)
- Email: [samuelraphael925@gmail.com](mailto:samuelraphael925@gmail.com)
