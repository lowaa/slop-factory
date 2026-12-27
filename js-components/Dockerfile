# Build context is the repo root (see test.sh): the packages here are
# root npm workspaces, installed against the root lockfile, and link to
# each other through it.
#
# One npm ci, in deps, shared by both test stages: unit runs on it as is,
# and storybook copies it onto the browser image. Both are Debian (glibc),
# so the native binaries some packages ship carry across the switch.
# Docker Official Images from whichever registry serves them
# (dev-tools/ci/docker_lib.sh's docker_build picks LIBRARY): each refuses
# anonymous pulls from CI's shared addresses at times.
ARG LIBRARY=mirror.gcr.io/library
FROM ${LIBRARY}/node:22-bookworm-slim AS deps

# storybook's browser comes from ci-playwright; nothing here needs one.
ENV PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1

WORKDIR /srv

COPY package.json package-lock.json .gitignore ./
COPY js-components/auth/package.json ./js-components/auth/package.json
COPY js-components/logging/package.json ./js-components/logging/package.json
COPY js-components/privacy/package.json ./js-components/privacy/package.json
COPY js-components/router/package.json ./js-components/router/package.json
COPY js-components/storage/package.json ./js-components/storage/package.json
COPY js-components/storybook-kit/package.json ./js-components/storybook-kit/package.json
COPY js-components/ui/package.json ./js-components/ui/package.json
COPY js-components/voice/package.json ./js-components/voice/package.json
COPY slop-bot/web-console/package.json ./slop-bot/web-console/package.json
COPY slop-bot/web-kanban/package.json ./slop-bot/web-kanban/package.json
COPY slop-voice/e2e/package.json ./slop-voice/e2e/package.json
RUN npm ci

COPY js-components ./js-components
COPY slop-bot/web-console ./slop-bot/web-console
COPY slop-bot/webapi/gen ./slop-bot/webapi/gen
COPY slop-bot/webapi/fixtures/dashboard.json slop-bot/webapi/fixtures/ticket.json ./slop-bot/webapi/fixtures/
COPY slop-bot/internal/webapi/dist ./slop-bot/internal/webapi/dist
# Test data js-components tests share with go-server-kit (copies:
# testdata/go-server-kit): auth/login's redirect cases and privacy/inventory's
# legal tables, kept while privacy is parked so its tests run by hand in an
# ATTACH=1 shell. The dockerignore whitelists just these.
COPY testdata/go-server-kit/auth/login/testdata/local_redirect_cases.json ./testdata/go-server-kit/auth/login/testdata/local_redirect_cases.json
COPY testdata/go-server-kit/privacy/inventory/testdata ./testdata/go-server-kit/privacy/inventory/testdata
# The codes that the Console's words.test.ts holds its wording to.
COPY slop-voice/README.md ./slop-voice/README.md
COPY slop-voice/docs/administration.md ./slop-voice/docs/administration.md

# The style guard (stylelint ratchet) runs from native_test.sh unit.
COPY stylelint.config.mjs ./stylelint.config.mjs
COPY dev-tools/style-check/stylelint_ratchet/ratchet.mjs ./dev-tools/style-check/stylelint_ratchet/ratchet.mjs
# And the oxlint ratchet (dev-tools/lint/README.md); every package's
# .oxlintrc.json extends the shared config.
COPY dev-tools/lint/oxlint.sh dev-tools/lint/ratchet.sh dev-tools/lint/findings.mjs dev-tools/lint/oxlintrc.base.json ./dev-tools/lint/
# slop-bot/web-console/test.sh runs its browser suites through it.
COPY dev-tools/browser/own_network.sh ./dev-tools/browser/own_network.sh

# lint, typecheck and the vitest suites (jsdom): Node only.
FROM deps AS unit

CMD ["js-components/native_test.sh", "unit"]

# The Storybook stories as browser tests, in the Chromium the Playwright image
# ships for the locked Playwright version. The tag must equal the npm
# `playwright` version in package-lock.json: Dependabot does not bump this
# image, so bump it with the package.
FROM mcr.microsoft.com/playwright:v1.65.2-noble AS storybook

ENV PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1

WORKDIR /srv

COPY --from=deps /srv /srv

CMD ["js-components/native_test.sh", "storybook"]
