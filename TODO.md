# TODO: PEX (Prediction EXchange)

Status as of 2026-12-09: rewritten as a simple Kalshi/Polymarket-style exchange. The old session/collateral version is in `_old/` (Go ignores it) and its data is in `data/_old/`.

## How it works now
- **Login:** username only, remembered by cookie. The name `admin` needs `ADMIN_PASSWORD`. Anyone can log in as any existing name.
- **Markets:** Yes/No (0–100¢, pays $1) or Number (min/max/tick). Optionally part of a series (e.g. "Session 1"), otherwise "Other".
- **Proposals:** users propose markets and they open immediately (no approval). Cards show "by <name>"; admin-made markets show no name.
- **Lifecycle:** all new markets open immediately. The admin can switch any open market (or a whole series) into an auction, and resting orders stay. Close and settle cancel all orders.
- **Auction:** orders collect without matching and the auction book shows a live estimated price and volume. Auction-only orders are allowed. At the open, everything that crosses fills at one price (most volume, then smallest imbalance, then the middle of any tie). Unfilled auction-only orders are cancelled and the rest stay in the book. A user can't place an auction order that crosses their own order.
- **Orders:** limit orders only, with an optional expiry (GTC, 1/5/15 min, 1 h, or a set time). In continuous trading, self-trade prevention cancels your own resting order. Limits: 200 open orders per user, 10,000 per order.
- **No collateral.** PnL is cash + qty × mark (settlement, else mid, else last trade, else middle of the range). Settle up afterwards from the admin CSVs.
- **Code:** `internal/engine` (engine.go, views.go), `internal/server/server.go` (SSE stream at `/api/stream`, actions via `POST /api/cmd`, saved to `DATA_DIR/state.json` within about 250 ms), and `public/` (index.html, app.js, style.css).

## To do
- [ ] The user looks through the UI and gives feedback (Claude does no browser or screenshot checks).
- [ ] Write `README.md`: how to run, env vars (`ADMIN_PASSWORD`, `DATA_DIR`, `PORT`, `HOST`), an admin runbook for a lecture (create series → New market ×N → Start auction → Open / uncross → Settle → download CSVs).
- [ ] Write `.gitignore`: dist/, data/, *.log, .env
- [ ] Optional: a question tracker or stopwatch for the admin, to help settle "how many questions" / "how long" markets.
- [ ] Optional: let the admin assign a series and edit the range when approving a proposal (today: approve, then Edit on the market page).
- [ ] Optional: if impersonation becomes a problem, add an optional PIN per name.
- [ ] Optional: delete `_old/` and `data/_old/` once the new version has been used for real.

## Running
- Go is at `C:\Program Files\Go\bin` (it may not be on PATH in old shells).
- Build: `go build -o dist/questions-trading.exe ./cmd/server`
- Run: `HOST=0.0.0.0 PORT=3000 ADMIN_PASSWORD=... ./dist/questions-trading.exe` (add `-dev` to serve `public/` from disk).
- Tests: `go test ./...` (3 engine tests: continuous matching/STP/settle, auction uncross, expiry).
- Hosting: frontend (`public/`) on GitHub Pages at https://rookie100100.github.io, served from the `gh-pages` branch. After changing `public/`, commit and run `git subtree push --prefix public origin gh-pages`. Backend runs on Jamie's PC, public via Tailscale Funnel (`tailscale funnel --bg 3000` → https://o11.taile5695f.ts.net, set in `public/config.js`). The server allows that origin via `ALLOW_ORIGINS`. Auth is a bearer token in localStorage (`?t=` for SSE/CSV); the cookie still works for same-origin.
