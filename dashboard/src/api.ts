// Typed client of the management API. The session cookie is HttpOnly; only the
// CSRF token and project are kept, for the lifetime of the tab.
export const STATUSES = ["new", "acknowledged", "investigating", "resolved", "regressed", "ignored", "archived"] as const;
export type Status = (typeof STATUSES)[number];

export interface IssueSummary {
  issue_id: string;
  status: Status;
  updated_at: number;
  occurrences: number;
  latest_event_id?: string;
  event_type?: string;
  title?: string;
}
export interface IssuePage {
  issues: IssueSummary[];
  next_cursor?: string;
}
export interface Frame {
  function?: string;
  file?: string;
  module?: string;
  address?: string;
  line?: number;
  column?: number;
}
export interface TelemetryEvent {
  event_id: string;
  event_type: string;
  timestamp?: string;
  application?: Record<string, string>;
  payload?: {
    type?: string;
    message?: string;
    category?: string;
    frames?: Frame[];
    causes?: { type: string; frames?: Frame[] }[];
    threads?: { frames?: Frame[] }[];
  };
  breadcrumbs?: { name: string }[];
}

export class ApiError extends Error {
  status: number;
  constructor(status: number) {
    super(`request failed with status ${status}`);
    this.status = status;
  }
}

export interface TabStore {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}
export interface Credentials {
  login: string;
  password: string;
  projectId: string;
  code: string;
}

const KEY = "argos.session";
const PROJECTS = "argos.projects";
const REMEMBERED = 10;

// Project identifiers are not secrets. They are the only values kept across tabs
// and restarts, to spare typing them again.
function recall(history: TabStore | null): string[] {
  try {
    const saved: unknown = JSON.parse(history?.getItem(PROJECTS) ?? "[]");
    return Array.isArray(saved) ? saved.filter((id): id is string => typeof id === "string").slice(0, REMEMBERED) : [];
  } catch {
    return [];
  }
}

export function createApi(store: TabStore, send: typeof fetch = (...args) => fetch(...args), history: TabStore | null = null) {
  let session: { project: string; csrf: string } | null = JSON.parse(store.getItem(KEY) ?? "null");

  async function request<T>(method: "GET" | "POST", path: string, body?: unknown): Promise<T> {
    const headers: Record<string, string> = {};
    if (body !== undefined) headers["content-type"] = "application/json";
    if (method === "POST" && session) headers["x-csrf-token"] = session.csrf;
    const response = await send(path, { method, headers, credentials: "same-origin", redirect: "error", body: body === undefined ? undefined : JSON.stringify(body) });
    if (!response.ok) {
      // An unauthenticated answer ends what this tab remembers.
      if (response.status === 401) forget();
      throw new ApiError(response.status);
    }
    return (response.status === 204 ? undefined : await response.json()) as T;
  }
  function remember(project: string, csrf: string) {
    session = { project, csrf };
    store.setItem(KEY, JSON.stringify(session));
  }
  function forget() {
    session = null;
    store.removeItem(KEY);
  }
  function base() {
    if (!session) throw new ApiError(401);
    return `/api/v1/projects/${encodeURIComponent(session.project)}`;
  }

  return {
    project: () => session?.project ?? null,
    projects: () => recall(history),
    async login({ login, password, projectId, code }: Credentials) {
      const result = await request<{ csrf_token: string }>("POST", "/api/v1/session/login", { login, password, project_id: projectId, code });
      remember(projectId, result.csrf_token);
      try {
        history?.setItem(PROJECTS, JSON.stringify([projectId, ...recall(history).filter(id => id !== projectId)].slice(0, REMEMBERED)));
      } catch {
        // Signing in does not depend on storage being available.
      }
    },
    // The server rotates the session, and ends it when the code is wrong.
    async proveMfa(code: string) {
      const project = session?.project;
      if (!project) throw new ApiError(401);
      try {
        const result = await request<{ csrf_token: string }>("POST", "/api/v1/session/mfa", { code });
        remember(project, result.csrf_token);
      } catch (error) {
        forget();
        throw error;
      }
    },
    async logout() {
      try {
        await request<void>("POST", "/api/v1/session/logout");
      } finally {
        forget();
      }
    },
    async listIssues({ status, cursor }: { status?: Status | ""; cursor?: string } = {}) {
      const query = new URLSearchParams({ limit: "25" });
      if (status) query.set("status", status);
      if (cursor) query.set("cursor", cursor);
      return request<IssuePage>("GET", `${base()}/issues?${query}`);
    },
    getEvent: async (id: string) => request<TelemetryEvent>("GET", `${base()}/events/${encodeURIComponent(id)}`),
    setStatus: async (issue: string, status: Status) => request<void>("POST", `${base()}/issues/${encodeURIComponent(issue)}/status`, { status }),
  };
}
export type Api = ReturnType<typeof createApi>;
