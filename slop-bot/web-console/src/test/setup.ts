import { cleanup } from "@testing-library/react";
import { afterEach } from "vitest";

afterEach(cleanup);

// jsdom has no viewport to scroll on router transitions.
if (typeof window !== "undefined") window.scrollTo = () => {};
