# @slop-factory/auth

> **Parked: this package's tests are off.** It is the browser half of go-server-kit's `auth` package. No app uses it yet, so its vitest and Storybook tests don't run in `js-components/test.sh`, `native_test.sh` or CI, and it may have drifted from the kit and from the packages it builds on. Lint and typecheck still run.
>
> **To turn them on**, in the pull request that first makes an app use it: delete the `js-components/auth` line from [`js-components/parked.txt`](../parked.txt), run `js-components/test.sh` and fix what has drifted. The `parked` linter (`dev-tools/lint/repo.sh`) fails any change that depends on it while it is still listed. To run its tests by hand meanwhile, from the repo root after `npm ci`: `npm test -w js-components/auth` and `npm run test:storybook -w js-components/auth`.

Sign-in, registration, password reset and invite pages, the session client and step-up sign-in, for an app served by go-server-kit's `auth` routes.
