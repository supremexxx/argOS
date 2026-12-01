import { useCallback, useEffect, useState } from "react";
import type { FormEvent } from "react";
import { ApiError, STATUSES } from "./api.ts";
import type { Api, Frame, IssueSummary, Status, TelemetryEvent } from "./api.ts";

// A TOTP code or a single-use recovery code.
const secondFactor = "[0-9]{6}|[a-z2-7]{4}(-[a-z2-7]{4}){3}";

function explain(error: unknown, signingIn = false) {
  if (!(error instanceof ApiError)) return "The server cannot be reached.";
  if (error.status === 429) return "Too many attempts. Wait a moment and try again.";
  if (error.status === 401) return signingIn ? "Sign-in refused. Check the credentials and use a new code." : "The session ended. Sign in again.";
  if (error.status === 404) return "Not found, or access requires a new MFA proof.";
  return `The request failed (${error.status}).`;
}

function field(form: HTMLFormElement, name: string) {
  return (form.elements.namedItem(name) as HTMLInputElement).value.trim();
}

function SignIn({ api, notice, onDone }: { api: Api; notice: string; onDone: () => void }) {
  const [error, setError] = useState(notice);
  const [busy, setBusy] = useState(false);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    setBusy(true);
    try {
      await api.login({
        login: field(form, "login"),
        password: (form.elements.namedItem("password") as HTMLInputElement).value,
        projectId: field(form, "project"),
        code: field(form, "code"),
      });
      onDone();
    } catch (failure) {
      setError(explain(failure, true));
      setBusy(false);
    }
  }
  return (
    <main className="card narrow">
      <h1>argOS</h1>
      <form onSubmit={submit}>
        <label>Login<input name="login" autoComplete="username" required /></label>
        <label>Password<input name="password" type="password" autoComplete="current-password" required /></label>
        <label>Project ID<input name="project" required pattern="[0-9a-f\-]{36}" list="known-projects" defaultValue={api.projects()[0] ?? ""} /></label>
        <datalist id="known-projects">{api.projects().map(id => <option key={id} value={id} />)}</datalist>
        <label>MFA or recovery code<input name="code" pattern={secondFactor} autoComplete="one-time-code" /></label>
        <button disabled={busy}>Sign in</button>
      </form>
      {error && <p role="alert">{error}</p>}
    </main>
  );
}

function Frames({ frames }: { frames: Frame[] }) {
  if (!frames.length) return <p className="muted">No stack frames.</p>;
  return (
    <ol className="frames">
      {frames.map((frame, index) => (
        <li key={index}>
          <code>{frame.function ?? frame.address ?? "(anonymous)"}</code>
          <span className="muted"> {frame.file ?? frame.module ?? ""}{frame.line === undefined ? "" : `:${frame.line}`}</span>
        </li>
      ))}
    </ol>
  );
}

function Detail({ api, issue, onChanged, onFailure }: { api: Api; issue: IssueSummary; onChanged: (status: Status) => void; onFailure: (error: unknown) => void }) {
  const [event, setEvent] = useState<TelemetryEvent | null>(null);
  useEffect(() => {
    let current = true;
    setEvent(null);
    if (issue.latest_event_id) {
      api.getEvent(issue.latest_event_id).then(
        value => { if (current) setEvent(value); },
        error => { if (current) onFailure(error); },
      );
    }
    return () => { current = false; };
  }, [api, issue.latest_event_id, onFailure]);

  async function triage(status: Status) {
    try {
      await api.setStatus(issue.issue_id, status);
      onChanged(status);
    } catch (error) {
      onFailure(error);
    }
  }
  const payload = event?.payload;
  return (
    <section className="card" aria-label="Incident detail">
      <h2>{payload?.type ?? payload?.category ?? issue.title ?? "Incident"}</h2>
      <p className="muted"><code>{issue.issue_id}</code></p>
      <label>Status
        <select value={issue.status} onChange={change => void triage(change.target.value as Status)}>
          {STATUSES.map(status => <option key={status}>{status}</option>)}
        </select>
      </label>
      {!issue.latest_event_id && <p className="muted">Its events have expired.</p>}
      {issue.latest_event_id && !event && <p className="muted">Loading the latest event…</p>}
      {event && (
        <>
          <h3>Latest event</h3>
          <dl>
            <dt>Type</dt><dd>{event.event_type}</dd>
            <dt>Time</dt><dd>{event.timestamp ?? "unknown"}</dd>
            <dt>Release</dt><dd>{event.application?.release} · {event.application?.environment}</dd>
            <dt>Message</dt><dd>{payload?.message ?? "none"}</dd>
          </dl>
          <h3>Stack</h3>
          <Frames frames={payload?.frames ?? payload?.threads?.[0]?.frames ?? []} />
          {payload?.causes?.map((cause, index) => (
            <div key={index}><h3>Caused by {cause.type}</h3><Frames frames={cause.frames ?? []} /></div>
          ))}
          {event.breadcrumbs && <><h3>Breadcrumbs</h3><ol>{event.breadcrumbs.map((crumb, index) => <li key={index}>{crumb.name}</li>)}</ol></>}
        </>
      )}
    </section>
  );
}

function Incidents({ api, onSignedOut }: { api: Api; onSignedOut: (notice: string) => void }) {
  const [status, setStatus] = useState<Status | "">("");
  const [issues, setIssues] = useState<IssueSummary[] | null>(null);
  const [cursor, setCursor] = useState<string | undefined>();
  const [selected, setSelected] = useState<string | null>(null);
  const [error, setError] = useState("");

  const fail = useCallback((failure: unknown) => {
    if (failure instanceof ApiError && failure.status === 401) onSignedOut(explain(failure));
    else setError(explain(failure));
  }, [onSignedOut]);

  const load = useCallback(async (after?: string) => {
    setError("");
    try {
      const page = await api.listIssues({ status, cursor: after });
      setIssues(previous => (after && previous ? [...previous, ...page.issues] : page.issues));
      setCursor(page.next_cursor);
    } catch (failure) {
      fail(failure);
    }
  }, [api, status, fail]);

  useEffect(() => {
    setIssues(null);
    setSelected(null);
    void load();
  }, [load]);

  async function prove(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    try {
      await api.proveMfa(field(form, "code"));
      form.reset();
      await load();
    } catch {
      onSignedOut("The code was refused and the session ended. Sign in again.");
    }
  }
  const current = issues?.find(issue => issue.issue_id === selected);
  return (
    <>
      <header>
        <h1>Incidents</h1>
        <label>Status
          <select value={status} onChange={change => setStatus(change.target.value as Status | "")}>
            <option value="">all</option>
            {STATUSES.map(value => <option key={value}>{value}</option>)}
          </select>
        </label>
        <button onClick={() => void load()}>Refresh</button>
        <button onClick={() => void api.logout().then(() => onSignedOut(""), () => onSignedOut(""))}>Sign out</button>
      </header>
      {error && (
        <div className="card" role="alert">
          <p>{error}</p>
          <form onSubmit={prove} className="inline">
            <label>New MFA or recovery code<input name="code" pattern={secondFactor} required /></label>
            <button>Verify</button>
          </form>
        </div>
      )}
      <main className="columns">
        <section className="card" aria-label="Incident list">
          {issues === null && !error && <p className="muted">Loading…</p>}
          {issues?.length === 0 && <p className="muted">No incident matches. This does not prove the application is healthy.</p>}
          <ul className="list">
            {issues?.map(issue => (
              <li key={issue.issue_id}>
                <button aria-pressed={issue.issue_id === selected} onClick={() => setSelected(issue.issue_id)}>
                  <strong>{issue.title || "Incident"}</strong>
                  <span>{issue.status}</span>
                  {issue.event_type && <span className="muted">{issue.event_type}</span>}
                  <span>{issue.occurrences} occurrence{issue.occurrences === 1 ? "" : "s"}</span>
                  <span className="muted">{new Date(issue.updated_at / 1000).toLocaleString()}</span>
                  <code>{issue.issue_id.slice(0, 8)}</code>
                </button>
              </li>
            ))}
          </ul>
          {cursor && <button onClick={() => void load(cursor)}>Load more</button>}
        </section>
        {current && (
          <Detail api={api} issue={current} onFailure={fail}
            onChanged={next => setIssues(list => list?.map(issue => (issue.issue_id === current.issue_id ? { ...issue, status: next } : issue)) ?? list)} />
        )}
      </main>
    </>
  );
}

export function App({ api }: { api: Api }) {
  const [signedIn, setSignedIn] = useState(() => api.project() !== null);
  const [notice, setNotice] = useState("");
  const signedOut = useCallback((message: string) => { setNotice(message); setSignedIn(false); }, []);
  return signedIn ? <Incidents api={api} onSignedOut={signedOut} /> : <SignIn api={api} notice={notice} onDone={() => setSignedIn(true)} />;
}
