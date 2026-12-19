// @vitest-environment node
import { join } from "node:path";
import { compile } from "sass";
import { checkAppTokens } from "@slop-factory/storybook-kit/design_tokens";
import { checkStoryCoverage } from "@slop-factory/storybook-kit/story_coverage";
import { uiStylesImporter } from "@slop-factory/ui/styles/scss_breakpoints";
import { REQUIRED_TOKENS } from "@slop-factory/ui/tokens";

const srcDir = join(import.meta.dirname, "..");
checkAppTokens({
  srcDir,
  rootCss: compile(join(srcDir, "index.scss"), { style: "compressed", importers: [uiStylesImporter] }).css,
  packages: [{ name: "ui", required: REQUIRED_TOKENS }],
  mustFindThemes: 3,
});
checkStoryCoverage({ srcDir, coveredByParent: {}, mustFind: 1 });
