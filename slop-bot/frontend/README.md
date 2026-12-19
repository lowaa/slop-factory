# Slop-bot frontend

From the repository root, install with `npm ci`. Run the app with
`npm run dev -w slop-bot/frontend` or open the component catalog with
`npm run storybook:slop-bot`. Both bind to loopback. Neither needs a
running service, generated files or Go.

## Checks

Run `npx playwright install chromium` once for local browser tests.
`slop-bot/frontend/test.sh unit` checks types, lint, styles, Vitest and the
Vite build. `slop-bot/frontend/test.sh storybook` checks stories in mobile
and desktop Chromium, including accessibility and control styling, then
runs Playwright against a fresh loopback Vite server. Omit the argument
for both suites. CI runs these through `js-components/test.sh`.

## Integration

The app uses the root path. The optional query parameters are `view`
(chat, work, attention, history or settings), `ticket` (a ticket ID in
Work), and `menu=open` for mobile navigation. The desktop layout shows
the same selection beside the list. Scroll positions last for this visit.
Only the appearance preference is saved locally.

`main.tsx` starts disconnected. Supply `Shell` with a `Connection` from
`src/model.ts` to render chat content and a ticket list or offer a real
retry operation. The model is for rendering only. Keep network mapping,
loading and retry ownership in the integration layer. Storybook uses
memory history and storage. The MSW response in the retry test is a
synthetic fixture and defines no server endpoint.

The theme selector could move into `js-components/ui` if another host
needs the same system, light and dark options.
