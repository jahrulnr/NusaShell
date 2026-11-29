# BL-26 FE — VERDICT

**Verdict: PASS 9/9**

| # | Criterion | Result |
|---|-----------|--------|
| 1 | Save = byte-exact PATCH; Accept uses new digest; disk identical | PASS |
| 2 | Invalid `400`: server sentence, editor text kept, proposal unchanged | PASS |
| 3 | Stale `409`: Read it again + Keep my text; Accept blocked; text kept | PASS |
| 4 | No longer pending: editor closes, queue reloads; no guessed outcome | PASS |
| 5 | Decided `· edited` only when API `edited: true` | PASS |
| 6 | Close with unsaved asks once; Discard → last saved bytes | PASS |
| 7 | Size cap not blocked client-side; server rejection + sentence shown | PASS |
| 8 | D-37: routes + editor alive after restart with `off` / `observe` | PASS |
| 9 | Regression: mode strip, learned delete, Decided list | PASS |

Base tree: `aa46f38b2dd8ac26ab2dd7c9217d6cb2124bcddd` (frozen `/tmp/qa-bl26fe/frozen`).
Isolation: `HOME=/tmp/qa-bl26fe/A/home`, `CONFIG_PATH=/tmp/qa-bl26fe/A/config.json`, `storage.dir=/tmp/qa-bl26fe/A/storage`, port **43994** (`:10994` untouched). No commit/push/checkout/`make test`.

## Gaps closed (eagle)

1. **Browser Accept after Save** — puppeteer + earlier live browser: PATCH body == editor bytes → Accept with new digest → disk `SKILL.md` byte-identical (`evidence/01-patch-req.json`, `01-accept-req.json`, `01-disk-after-accept.txt`; screenshots `01-saved-*`, `01-after-accept-1280.png`). Also first live session: `fe-accept-demo` → digest `535e9eca…` → Decided `Accepted fe-accept-demo · edited`.
2. **Over-budget screenshot** — restarted with `catalog_max_bytes: 64`; Save stayed enabled; server `409` with `overage: 1487` and detail shown in panel (`07-budget-reject-1280/390.png`, `07-budget-api.txt`, `07-budget-panel.txt`).
3. **D-37 live** — full restart with `improvement: off` then `observe`; `GET` proposals/one/decisions all `200`; editor textarea + Save present (`08-d37-*-editor-*.png`, `08-d37-*.json`).

## Notes

- Opening the proposal panel is via the queue **Dismiss** control (sets `sheetId`); that matches product wiring, not a separate “Edit” button.
- `DecidedSection` loads once on mount and does not subscribe to `onDecided`; after Accept the queue/catalog refresh immediately, but the Decided list needs a remount/reload to show the new row. After reload, markers are correct (`· edited` only when `edited === true`; `fe-unedited-demo` has no marker).
- Externally decided while the panel is open: Save surfaces the stale gate (`already decided`); **Read it again** → live `GET` is `404` → panel closes and queue reloads without guessing accepted/dismissed (aligned with “don’t guess”). History after reload lists `Dismissed …`.

## Artefacts

- Screenshots: `qa/bl26fe/screenshots/` (390 + 1280 for scored states)
- Evidence: `qa/bl26fe/evidence/`
- Logs: `qa/bl26fe/logs/`
