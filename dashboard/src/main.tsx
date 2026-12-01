import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { createApi } from "./api.ts";
import { App } from "./app.tsx";
import "./styles.css";

function history() {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

const api = createApi(window.sessionStorage, undefined, history());
createRoot(document.getElementById("root")!).render(<StrictMode><App api={api} /></StrictMode>);
