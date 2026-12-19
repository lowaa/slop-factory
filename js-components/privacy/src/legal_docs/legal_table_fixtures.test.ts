// @vitest-environment node
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { cookieTable, dataFlow, retention, subProcessors } from "./legal_table_fixtures";

// dev-tools/ci/kit_fixtures.sh checks these copies against the workspace's
// selected version of go-server-kit.
const goldens = fileURLToPath(new URL("../../../../testdata/go-server-kit/privacy/inventory/testdata/", import.meta.url));

describe("legal table fixtures", () => {
  it.each([
    ["cookie_table", cookieTable],
    ["data_flow", dataFlow],
    ["retention", retention],
    ["sub_processors", subProcessors],
  ])("are the kit's %s table, as it generates it", (name, fixture) => {
    expect(fixture, `copy ${name}.golden.md into legal_table_fixtures.ts by hand`).toBe(
      readFileSync(`${goldens}${name}.golden.md`, "utf8"),
    );
  });
});
