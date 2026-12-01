import { createServer } from "node:https";
import { readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";
import { ingestForAck } from "../protocol/contracts/v1/wire-envelope.mjs";
import { openStorage } from "./storage.mjs";
import { loadPrivacyPolicies } from "./privacy-config.mjs";

function onlyHeader(request, name) {
  let count=0;
  for (let i=0; i<request.rawHeaders.length; i+=2) if (request.rawHeaders[i].toLowerCase()===name) count++;
  return count===1 ? request.headers[name] : null;
}
function respond(response,status,body) {
  response.writeHead(status,{ "content-type":"application/json", "cache-control":"no-store", "x-content-type-options":"nosniff" });
  response.end(JSON.stringify(body ?? {error:status===401 ? "unauthorized" : "request_failed"}));
}
// Exact web origins allowed to call ingestion from a browser. No wildcard; plain
// HTTP is accepted for a loopback page only.
export function parseOrigins(value = []) {
  const list=typeof value === "string" ? value.split(",").map(item=>item.trim()).filter(Boolean) : value;
  const fail=reason=>{ throw new Error(`invalid ingestion origins: ${reason}`); };
  if (!Array.isArray(list) || list.length>100) fail("expected at most 100 origins");
  return new Set(list.map(origin => {
    let url;
    try { url=new URL(origin); } catch { return fail(`not an origin ${JSON.stringify(origin)}`); }
    const loopback=["localhost","127.0.0.1","[::1]"].includes(url.hostname);
    if (url.origin !== origin || (url.protocol !== "https:" && !(url.protocol === "http:" && loopback))) fail(`expected an exact https origin, got ${JSON.stringify(origin)}`);
    return origin;
  }));
}

// Unauthenticated callers share one storage check per second.
function readinessProbe(storage) {
  let checked=0, pending;
  async function check() {
    let timer;
    const timeout=new Promise(resolve=>{ timer=setTimeout(()=>resolve(false),2000); });
    try { return await Promise.race([storage.ready?.() ?? false, timeout]) === true; }
    catch { return false; }
    finally { clearTimeout(timer); }
  }
  return () => {
    if (!pending || Date.now()-checked>=1000) { checked=Date.now(); pending=check(); }
    return pending;
  };
}
export const defaultLimits=Object.freeze({ key:{ rate:50, burst:100 }, rejected:{ rate:1, burst:30 } });
// Token buckets held in memory by this process, with a bounded number of keys.
export function createLimiter({ rate, burst }, now=Date.now) {
  const buckets=new Map();
  function current(key) {
    const time=now(), saved=buckets.get(key);
    const tokens=saved ? Math.min(burst, saved.tokens+(time-saved.time)/1000*rate) : burst;
    return { tokens, time };
  }
  function store(key,state) {
    buckets.delete(key);
    buckets.set(key,state);
    // The least recently used bucket makes room.
    if (buckets.size>10000) buckets.delete(buckets.keys().next().value);
  }
  const wait=tokens=>Math.max(1,Math.ceil((1-tokens)/rate));
  return {
    // Seconds to wait before the next request, or 0 when one is available.
    blocked(key) { const state=current(key); return state.tokens>=1 ? 0 : wait(state.tokens); },
    take(key) {
      const state=current(key);
      if (state.tokens<1) { store(key,state); return wait(state.tokens); }
      state.tokens--; store(key,state); return 0;
    }
  };
}
export function createIngestionHandler(storage, policies = new Map(), origins = new Set(), limits = defaultLimits) {
  if (!storage || typeof storage.resolve !== "function" || typeof storage.commit !== "function") throw new TypeError("invalid storage");
  let active=0;
  const isReady=readinessProbe(storage);
  const perKey=limits.key && createLimiter(limits.key), rejected=limits.rejected && createLimiter(limits.rejected);
  const slowDown=(res,seconds)=>{ res.setHeader("retry-after",String(seconds)); return respond(res,429); };
  return async (req,res) => {
    res.on("error",()=>{});
    if (!req.socket.encrypted) return respond(res,403);
    if (req.url === "/health/live" || req.url === "/health/ready") {
      if (req.method !== "GET" && req.method !== "HEAD") { res.setHeader("allow","GET, HEAD"); return respond(res,405); }
      const ok=req.url === "/health/live" || await isReady();
      return respond(res,ok ? 200 : 503,{status:ok ? "ok" : "unavailable"});
    }
    if (req.url !== "/api/ingest/v1/envelopes") return respond(res,404);
    if (origins.size) {
      // Cookies are never allowed: the collection key stays the only credential.
      res.setHeader("vary","Origin");
      const origin=onlyHeader(req,"origin");
      if (typeof origin==="string" && origins.has(origin)) {
        res.setHeader("access-control-allow-origin",origin);
        res.setHeader("access-control-expose-headers","retry-after");
        if (req.method==="OPTIONS" && req.headers["access-control-request-method"]==="POST") {
          res.writeHead(204,{ "access-control-allow-methods":"POST", "access-control-allow-headers":"authorization, content-type, content-encoding", "access-control-max-age":"600" });
          return res.end();
        }
      }
    }
    if (req.method !== "POST") { res.setHeader("allow","POST"); return respond(res,405); }
    const authorization=onlyHeader(req,"authorization");
    if (typeof authorization!=="string" || !authorization.startsWith("Bearer ")) return respond(res,401);
    const address=req.socket.remoteAddress ?? "";
    // An address that keeps presenting bad keys is refused before any lookup.
    const refused=rejected?.blocked(address);
    if (refused) return slowDown(res,refused);
    if (active >= 16) { res.setHeader("retry-after","2"); return respond(res,503); }
    active++;
    try {
      let scope;
      try { scope=await storage.resolve(authorization.slice(7)); } catch { return respond(res,503); }
      if (!scope) { rejected?.take(address); return respond(res,401); }
      const limited=perKey?.take(scope.credential_id);
      if (limited) return slowDown(res,limited);
      const type=onlyHeader(req,"content-type");
      if (type!=="application/json") return respond(res,415);
      const headers=req.rawHeaders.filter((_,i)=>i%2===0).map(x=>x.toLowerCase());
      if (headers.filter(x=>x==="content-encoding").length>1) return respond(res,415);
      const encoding=req.headers["content-encoding"] ?? "identity";
      const result=await ingestForAck(req,{ projectId:scope.project_id, encoding, policy:policies.get(scope.project_id), commitEvent:(_project,event)=>storage.commit(scope,event) });
      respond(res,result.status,result.body);
    } catch { if (!res.headersSent && !res.destroyed) respond(res,503); }
    finally { active--; }
  };
}

export async function startIngestion({engine,sqlitePath,connectionString,certPath,keyPath,privacyCatalogPath,allowedOrigins,limits,host="127.0.0.1",port=8444}) {
  if (!certPath || !keyPath) throw new Error("TLS certificate and key are required");
  const tls={cert:readFileSync(certPath),key:readFileSync(keyPath),minVersion:"TLSv1.2"};
  const policies=privacyCatalogPath === undefined ? new Map() : loadPrivacyPolicies(privacyCatalogPath);
  const origins=parseOrigins(allowedOrigins);
  const storage=await openStorage({engine,sqlitePath,connectionString});
  const server=createServer(tls,createIngestionHandler(storage,policies,origins,limits));
  server.requestTimeout=15000; server.headersTimeout=10000; server.keepAliveTimeout=5000; server.maxConnections=128;
  try { await new Promise((resolve,reject)=>{ server.once("error",reject); server.listen(port,host,resolve); }); }
  catch(error) { await storage.close(); throw error; }
  server.on("close",()=>{ void storage.close(); });
  return server;
}
// ARGOS_INGEST_RATE sets requests per second for one key; 0 disables both limits.
export function limitsFrom(value) {
  if (value === undefined || value === "") return defaultLimits;
  const rate=Number(value);
  if (!Number.isInteger(rate) || rate<0 || rate>100000) throw new Error("invalid ingestion rate");
  return rate === 0 ? {} : { key:{ rate, burst:2*rate }, rejected:defaultLimits.rejected };
}
// A secret may come from a file named by the same setting suffixed with _FILE.
export function secret(name, env=process.env) {
  const path=env[name+"_FILE"];
  if (!path) return env[name];
  if (env[name]) throw new Error("secret set twice");
  const value=readFileSync(path,"utf8").replace(/[\r\n]+$/,"");
  if (!value || value.length>4096) throw new Error("invalid secret file");
  return value;
}
if (process.argv[1] && import.meta.url===pathToFileURL(process.argv[1]).href) {
  const port=Number(process.env.ARGOS_INGEST_PORT ?? 8444);
  if (!Number.isInteger(port) || port<1 || port>65535) throw new Error("invalid port");
  try {
    const server=await startIngestion({ engine:process.env.ARGOS_ENGINE, sqlitePath:process.env.ARGOS_SQLITE_PATH, connectionString:secret("ARGOS_DATABASE_URL"), certPath:process.env.ARGOS_TLS_CERT, keyPath:process.env.ARGOS_TLS_KEY, privacyCatalogPath:process.env.ARGOS_PRIVACY_CATALOG, allowedOrigins:process.env.ARGOS_INGEST_ORIGINS, limits:limitsFrom(process.env.ARGOS_INGEST_RATE), host:process.env.ARGOS_INGEST_HOST ?? "127.0.0.1", port });
    for (const signal of ["SIGINT","SIGTERM"]) process.once(signal,()=>server.close());
  } catch (error) {
    console.error(/^invalid (privacy catalog|ingestion origins):/.test(error.message) ? error.message : "ingestion startup failed");
    process.exitCode=1;
  }
}
