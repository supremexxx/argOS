import assert from "node:assert/strict";
import test from "node:test";
import { ApiError, createApi } from "../src/api.ts";

function tab() {
  const items = new Map<string, string>();
  return { items, getItem: (key: string) => items.get(key) ?? null, setItem: (key: string, value: string) => { items.set(key, value); }, removeItem: (key: string) => { items.delete(key); } };
}
type Call = { path: string; init: RequestInit };
function server(...replies: Response[]) {
  const calls: Call[] = [];
  const send = (async (path: string, init: RequestInit) => { calls.push({ path, init }); return replies.shift()!; }) as unknown as typeof fetch;
  return { calls, send };
}
const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });
const project = "00000000-0000-4000-8000-000000000002";
const credentials = { login: "owner@example.test", password: "synthetic", projectId: project, code: "123456" };

test("keeps only the project and CSRF token, and sends the token with changes", async () => {
  const store = tab();
  const target = server(json({ csrf_token: "first" }), json({ issues: [] }), new Response(null, { status: 204 }), json({ csrf_token: "second" }), new Response(null, { status: 204 }));
  const api = createApi(store, target.send);
  await api.login(credentials);
  assert.deepEqual(JSON.parse(store.items.get("argos.session")!), { project, csrf: "first" });
  await api.listIssues({ status: "new", cursor: "a.b" });
  await api.setStatus("issue", "resolved");
  await api.proveMfa("654321");
  await api.logout();
  assert.equal(target.calls[1].path, `/api/v1/projects/${project}/issues?limit=25&status=new&cursor=a.b`);
  const tokens = target.calls.map(call => (call.init.headers as Record<string, string>)["x-csrf-token"]);
  assert.deepEqual(tokens, [undefined, undefined, "first", "first", "second"]);
  assert.ok(target.calls.every(call => call.init.credentials === "same-origin" && call.init.redirect === "error"));
  assert.equal(store.items.size, 0);
});

test("forgets the session when the server ends it", async () => {
  for (const [reply, action] of [[json({}, 401), "list"], [json({}, 403), "mfa"]] as const) {
    const store = tab();
    const api = createApi(store, server(json({ csrf_token: "t" }), reply).send);
    await api.login(credentials);
    await assert.rejects(action === "list" ? api.listIssues() : api.proveMfa("000000"), ApiError);
    assert.equal(api.project(), null);
    assert.equal(store.items.size, 0);
  }
});

test("a refused read keeps the session for a new MFA proof", async () => {
  const api = createApi(tab(), server(json({ csrf_token: "t" }), json({}, 404)).send);
  await api.login(credentials);
  await assert.rejects(api.listIssues(), (error: ApiError) => error.status === 404);
  assert.equal(api.project(), project);
});

test("remembers the projects that signed in, newest first", async () => {
  const history = tab();
  const ids = Array.from({ length: 12 }, (_, index) => `00000000-0000-4000-8000-0000000000${String(index).padStart(2, "0")}`);
  const target = server(...[...ids, ids[5]].map(() => json({ csrf_token: "t" })), json({}, 401));
  const api = createApi(tab(), target.send, history);
  for (const projectId of [...ids, ids[5]]) await api.login({ ...credentials, projectId });
  await assert.rejects(api.login({ ...credentials, projectId: "refused" }), ApiError);
  const known = api.projects();
  assert.deepEqual([known.length, known[0], known[1]], [10, ids[5], ids[11]]);
  assert.equal(new Set(known).size, 10);
  assert.ok(![...history.items.values()].join().includes("synthetic"));
  history.items.set("argos.projects", "not json");
  assert.deepEqual(api.projects(), []);
  assert.deepEqual(createApi(tab(), target.send).projects(), []);
});
