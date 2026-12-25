# @slop-factory/logging

> **Parked: this package's tests are off.** It is the browser half of go-server-kit's logging: its records go to the kit's OpenTelemetry proxy (`privacy/otelproxy`), which applies the privacy tiers. No app uses it yet, so its vitest and Storybook tests don't run in `js-components/test.sh`, `native_test.sh` or CI, and it may have drifted from the kit and from the packages it builds on. Lint and typecheck still run.
>
> **To turn them on**, in the pull request that first makes an app use it: delete the `js-components/logging` line from [`js-components/parked.txt`](../parked.txt), run `js-components/test.sh` and fix what has drifted. The `parked` linter (`dev-tools/lint/repo.sh`) fails any change that depends on it while it is still listed. To run its tests by hand meanwhile, from the repo root after `npm ci`: `npm test -w js-components/logging`.

The browser logger (console and OpenTelemetry), error reporting and trace context, with the analytics tier gated on consent (go-server-kit's `privacy/README.md`).
