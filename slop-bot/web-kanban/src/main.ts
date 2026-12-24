import "./styles/index.scss";
import { App } from "./app";

const root = document.getElementById("app");
if (!root) throw new Error("#app not found");

const app = new App(root);
app.start();
