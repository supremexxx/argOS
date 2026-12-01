import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { createApi } from "./api.ts";
import { App } from "./app.tsx";
import "./styles.css";

const api = createApi(window.sessionStorage);
createRoot(document.getElementById("root")!).render(<StrictMode><App api={api} /></StrictMode>);
