# CSS coverage

`coverage.sh` lists the style rules nothing uses, per SCSS file, from what a
browser actually applied. A grep of class names cannot say that: it misses
names built at runtime (`range-bar--${state}`) and cannot tell which rules
apply. It removes nothing; deleting is a decision per rule (below).

```
dev-tools/style-check/coverage/coverage.sh [--out <dir>] [--site <dir>]... [--e2e <dir>]... [--include <path-prefix>]...
```

Needs `npm ci` at the repo root and Playwright's Chromium. It runs on the
host. A full run takes several minutes. It writes `<out>/report.md` and
`report.json` (default out: `./css-coverage`) and keeps the raw captures in
`<out>/captures/`, so a report can be remade with `report.mjs` without
rendering again.

## How it works

1. **Stories.** For each site in `config.json`, `collect_stories.mjs`
   starts the site's Storybook *dev server* and renders every story in each of
   the site's colour schemes at the desktop and phone viewports, so a rule that
   only a dark scheme or a phone applies counts. The dev server, because only
   its styles carry source maps (`css.devSourcemap`, turned on by a scratch
   config dir `.storybook-css-coverage/` next to the site's own, removed at the
   end); a production build's CSS has none.
2. **Usage.** Chromium's `CSS.startRuleUsageTracking` says which rules matched
   an element (`lib/recorder.mjs`). Playwright's `page.coverage` is not used:
   it skips the `<style>` elements the dev server injects.
3. **State-dependent rules.** A rule such as `.button:hover` never matches
   while a story is only rendered. When a rule was not used, its selector with
   the user-caused parts taken off (`:hover`, `:focus`, `::before`...) is tried
   with `querySelector`; if that matches, the rule is *reachable*, not unused.
4. **Optional captures.** Pass a directory of browser captures with
   `--e2e`. The report matches rules without source maps by at-rule context
   and selector. A selector rewritten during a build may remain listed.
   `collect_pages.mjs` writes such a capture for a site that is not a
   Storybook (the stories have `collect_stories.mjs`):

   ```
   node dev-tools/style-check/coverage/collect_pages.mjs --out <capture.json> --viewports <config.json> [--scheme light]... [--workers <n>] <url>...
   ```

   Put the captures in a directory and pass it as `--e2e` above.
5. **Report.** Each dev-server rule is mapped back to its SCSS line through the
   source map. A rule is listed only if no story used it, no story reached it,
   and no e2e capture used a rule with the same context and selector.

## Reading the report

Per file: rules, used, reachable, used through the same selector elsewhere, unused. Rules
that several places emit from one source line (a mixin, an `@each`) count once,
as used if any of them was.

Not covered: `@keyframes`, `@font-face`, custom properties, and rules in a
stylesheet no story or e2e page loads (those do not appear at all).

## Triage

Unused in the report is not removable. For each rule:

- **delete** it if no code can produce its class: read the components,
  including class names built at runtime (`grep` the prefix, not only the full
  name);
- **add a story** that shows the state (error, empty, loading) if a component
  can produce it; that also fixes a story gap;
- **keep** it, with a one-line reason in the PR.

## Tests

Run `bats/run.sh dev-tools/style-check/coverage` with Playwright's Chromium
installed. The dev-tools CI job runs these tests.
The `coverage.sh` tests render a one-story fixture Storybook
(`testdata/site`) through their own config (`testdata/config.json`, passed
as `CSS_COVERAGE_CONFIG`), rather than a package's: a real one would take
minutes, and would tie these tests to that package's stories.
