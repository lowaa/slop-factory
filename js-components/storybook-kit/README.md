# storybook-kit

App-agnostic Storybook test tooling. The kit knows nothing about any app:
providers, exemption maps, theme switches and client objects are passed in
(`src/no_app_imports.test.ts` enforces that nothing is imported from an app).
When an app needs different behaviour, add an option here rather than forking
the code back into the app.

- `default_style_check`: fails a story whose form controls look like the
  browser's default. `themes` takes the app's theme switches
  (`rootAttributeTheme` covers an attribute on the root); with none, the page
  is checked as it is. The file imports nothing, so an e2e suite can compile
  and inject it into a page.
- `story_coverage`: `checkStoryCoverage({ srcDir, coveredByParent, mustFind })`
  from a thin `story_coverage.test.ts` holding the app's exemption map.
- `design_tokens`: shared components read `var(--token)` with no fallback, so
  a host that lacks the token leaves the property unset. `checkPackageTokens`
  (from a package's `tokens.test.ts`) fails when the package's styles read a
  token its `REQUIRED_TOKENS`/`INTERNAL_TOKENS` (`src/tokens.ts`) don't list,
  or when `preview_tokens.scss` (below) doesn't define a required one in every
  theme. `checkAppTokens` (from the app's `design_tokens.test.ts`) fails when
  the app doesn't define, in every theme of its compiled root stylesheet, a
  token a package requires or its own stylesheets read.
- `.storybook/preview_tokens.scss`: the tokens every package's Storybook canvas supplies,
  `@use`d from each package's `.storybook/preview.scss`.
- `api_guard`: `createApiGuard(client)` makes every method of a client fail a
  story unless stubbed, even if the component swallowed the error.

- `vitest_config`: `storybookVitestConfig(options)` for the real-browser
  `*.stories.tsx` runner (fresh dependency scan and an ephemeral API port per
  run) and `jsdomVitestConfig(options)` for the jsdom component tests (which
  run `./src/test/setup.ts`).
- `vitest_setup`: the shared jsdom setup (`jest-dom` matchers and RTL cleanup
  between tests), imported by each jsdom package's `src/test/setup.ts`.

`vitest_config` imports `@storybook/addon-vitest` and
`@vitest/browser-playwright` from the workspace install. Those packages must
resolve to the single root-hoisted copy the apps use: a copy nested in the kit
would be a second Storybook instance, and stories would run against it with
mocks not resetting between stories. Keep the kit's and the apps' Storybook
and Vitest dependency versions aligned.
