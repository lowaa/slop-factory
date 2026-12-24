import { App } from "./app";
import { ThemeController } from "./theme";

const root = document.getElementById("app");
if (!root) throw new Error("#app not found");

const theme = new ThemeController();
const app = new App(root, theme);
app.start();
