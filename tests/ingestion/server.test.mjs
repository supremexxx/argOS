import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash, randomBytes } from "node:crypto";
import { readFile, mkdtemp, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { request } from "node:https";
import { Readable } from "node:stream";
import { EventEmitter } from "node:events";
import { DatabaseSync } from "node:sqlite";
import { readdirSync } from "node:fs";
import { gzipSync } from "node:zlib";
import { Client } from "pg";
import test from "node:test";
import { startIngestion, createIngestionHandler, parseOrigins, createLimiter, limitsFrom, defaultLimits, secret } from "../../ingestion/server.mjs";
import { openStorage } from "../../ingestion/storage.mjs";
import { filterForPersistence } from "../../protocol/contracts/v1/privacy.mjs";
import envelope from "../../protocol/fixtures/v1/valid-error-envelope.json" with { type: "json" };

const org="00000000-0000-4000-8000-000000000001", project="00000000-0000-4000-8000-000000000002", env="00000000-0000-4000-8000-000000000003", key="00000000-0000-4000-8000-000000000004";
const names=readdirSync(new URL("../../core/migrations/sqlite/",import.meta.url)).filter(name=>name.endsWith(".sql")).sort().map(name=>name.slice(0,-4));

test("secrets come from the environment or from one file", async t => {
  const dir=await mkdtemp("/tmp/argos-secret-"); t.after(()=>rm(dir,{recursive:true,force:true}));
  const path=join(dir,"url"); await writeFile(path,"postgres://example\n");
  assert.equal(secret("ARGOS_DATABASE_URL",{ARGOS_DATABASE_URL:"plain"}),"plain");
  assert.equal(secret("ARGOS_DATABASE_URL",{ARGOS_DATABASE_URL_FILE:path}),"postgres://example");
  assert.throws(()=>secret("ARGOS_DATABASE_URL",{ARGOS_DATABASE_URL:"plain",ARGOS_DATABASE_URL_FILE:path}),/set twice/);
  await writeFile(path,"\n");
  assert.throws(()=>secret("ARGOS_DATABASE_URL",{ARGOS_DATABASE_URL_FILE:path}),/invalid secret file/);
});
for (const engine of ["sqlite3","postgres"]) test(`${engine} ingestion HTTPS to durable scoped ACK`, async t => {
  const dir=await mkdtemp("/tmp/argos-ingest-"); let pgCtl, client, db, server;
  t.after(async()=>{ if(server) await new Promise(resolve=>server.close(resolve)); if(client) await client.end(); if(db) db.close(); if(pgCtl) pgCtl("stop","-m","fast"); await rm(dir,{recursive:true,force:true}); });
  let connectionString, sqlitePath=join(dir,"data.db");
  if(engine==="postgres") {
    const bin=execFileSync("pg_config",["--bindir"],{encoding:"utf8"}).trim();
    const run=(tool,args)=>execFileSync(join(bin,tool),args,{timeout:60000,stdio:"pipe"});
    const data=join(dir,"cluster"); run("initdb",["-D",data,"-U","argos_test","-A","trust","--no-locale","-E","UTF8"]);
    pgCtl=(...args)=>run("pg_ctl",["-D",data,"-w","-l",join(dir,"pg.log"),...args]);
    pgCtl("start","-o",`-h '' -k ${dir} -p 15432 -c fsync=on -c synchronous_commit=on`);
    connectionString=`postgresql://argos_test@localhost:15432/postgres?host=${encodeURIComponent(dir)}`;
    client=new Client({connectionString}); await client.connect();
  } else { db=new DatabaseSync(sqlitePath); db.exec("PRAGMA foreign_keys=ON; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL"); }
  const dialect=engine==="sqlite3"?"sqlite":"postgres";
  async function run(sql,args=[]) { if(db) return db.prepare(sql.replace(/\$(\d+)/g,"?$1")).all(...args); return (await client.query(sql,args)).rows; }
  if(db) db.exec("CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY,checksum TEXT NOT NULL)"); else await client.query("CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY,checksum TEXT NOT NULL)");
  for(const [index,name] of names.entries()) {
    const text=await readFile(new URL(`../../core/migrations/${dialect}/${name}.sql`,import.meta.url),"utf8");
    if(db) db.exec(text); else await client.query(text);
    await run("INSERT INTO schema_migrations VALUES($1,$2)",[index+1,createHash("sha256").update(text).digest("hex")]);
  }
  const secretBytes=randomBytes(32), secret="argos_ingest_"+secretBytes.toString("base64url"), fingerprint=createHash("sha256").update(secretBytes).digest();
  await run("INSERT INTO organizations VALUES($1,'org')",[org]);
  await run("INSERT INTO projects VALUES($1,$2,'project')",[project,org]);
  await run("INSERT INTO environments(project_id,environment_id,name) VALUES($1,$2,'prod')",[project,env]);
  await run("INSERT INTO credentials(org_id,credential_id,project_id,kind,fingerprint,expires_at) VALUES($1,$2,$3,'ingestion',$4,$5)",[org,key,project,fingerprint,Date.now()*1000+3600e6]);
  await run("INSERT INTO collection_key_scopes VALUES($1,$2,$3,$4)",[org,key,project,env]);
  const cert=join(dir,"cert.pem"), tlsKey=join(dir,"key.pem");
  execFileSync("openssl",["req","-x509","-newkey","rsa:2048","-nodes","-keyout",tlsKey,"-out",cert,"-subj","/CN=localhost","-days","1"],{stdio:"ignore"});
  server=await startIngestion({engine,sqlitePath,connectionString,certPath:cert,keyPath:tlsKey,port:0});
  const send=(body,opts={})=>new Promise((resolve,reject)=>{
    const req=request({host:"127.0.0.1",port:server.address().port,path:opts.path??"/api/ingest/v1/envelopes",method:"POST",rejectUnauthorized:false,headers:{"content-type":"application/json",authorization:"Bearer "+(opts.secret??secret),...(opts.gzip?{"content-encoding":"gzip"}:{})}},res=>{let chunks=[];res.on("data",x=>chunks.push(x));res.on("end",()=>resolve({status:res.statusCode,body:JSON.parse(Buffer.concat(chunks).toString())}));});
    req.on("error",reject); req.end(opts.gzip?gzipSync(body):body);
  });
  const body=Buffer.from(JSON.stringify(envelope));
  assert.equal((await send(body,{secret:"argos_bad"})).status,401);
  const first=await send(body,{gzip:true}); assert.equal(first.status,200); assert.equal(first.body.results[0].status,"accepted");
  assert.equal((await send(body)).body.results[0].status,"duplicate");
  const changed=structuredClone(envelope); changed.events[0].severity="fatal";
  assert.equal((await send(Buffer.from(JSON.stringify(changed)))).body.results[0].code,"id_conflict");
  const [stored]=await run("SELECT e.environment_id,p.body FROM events e JOIN event_payloads p ON p.project_id=e.project_id AND p.event_id=e.event_id WHERE e.project_id=$1",[project]);
  assert.equal(stored.environment_id,env); assert(!stored.body.includes(envelope.events[0].payload.message));
  assert.equal(Number((await run("SELECT COUNT(*) AS n FROM jobs WHERE project_id=$1",[project]))[0].n),1);
  assert.equal((await send(Buffer.from('{"events":'))).status,400);
  assert.equal((await send(Buffer.alloc(5*1024*1024+1,32))).status,413);
  assert.equal((await send(body,{path:"/api/ingest/v1/envelopes?project=elsewhere"})).status,404);
  const precise=structuredClone(envelope); precise.events[0].event_id="00000000-0000-4000-8000-000000000013"; precise.events[0].timestamp="2024-01-02T03:04:05.123456Z";
  assert.equal((await send(Buffer.from(JSON.stringify(precise)))).body.results[0].status,"accepted");
  assert.equal(Number((await run("SELECT occurred_at FROM events WHERE event_id=$1",[precise.events[0].event_id]))[0].occurred_at),Date.parse("2024-01-02T03:04:05.123Z")*1000+456);
  const partial=structuredClone(envelope), invalid=structuredClone(envelope.events[0]);
  partial.events[0].event_id="00000000-0000-4000-8000-000000000011";
  invalid.event_id="00000000-0000-4000-8000-000000000012"; delete invalid.payload;
  partial.events.push(invalid);
  const partialReply=await send(Buffer.from(JSON.stringify(partial)));
  assert.deepEqual(partialReply.body.results.map(x=>x.status),["accepted","rejected_permanent"]);
  assert.equal(Number((await run("SELECT COUNT(*) AS n FROM events WHERE event_id=$1",[invalid.event_id]))[0].n),0);
  const race=structuredClone(envelope); race.events[0].event_id="00000000-0000-4000-8000-000000000010";
  const outcomes=await Promise.all([send(Buffer.from(JSON.stringify(race))),send(Buffer.from(JSON.stringify(race)))]);
  assert.deepEqual(outcomes.map(x=>x.body.results[0].status).sort(),["accepted","duplicate"]);
  const otherEnv="00000000-0000-4000-8000-000000000005", otherKey="00000000-0000-4000-8000-000000000006", otherBytes=randomBytes(32), otherSecret="argos_ingest_"+otherBytes.toString("base64url");
  await run("INSERT INTO environments(project_id,environment_id,name) VALUES($1,$2,'staging')",[project,otherEnv]);
  await run("INSERT INTO credentials(org_id,credential_id,project_id,kind,fingerprint,expires_at) VALUES($1,$2,$3,'ingestion',$4,$5)",[org,otherKey,project,createHash("sha256").update(otherBytes).digest(),Date.now()*1000+3600e6]);
  await run("INSERT INTO collection_key_scopes VALUES($1,$2,$3,$4)",[org,otherKey,project,otherEnv]);
  assert.equal((await send(body,{secret:otherSecret})).body.results[0].code,"id_conflict");
  const catalog=join(dir,"privacy.json");
  await writeFile(catalog,JSON.stringify({
    [project]:{"application.id":["example.test"],"sdk.name":["synthetic"],"payload.type":["ExampleError","OtherError"],"payload.frames[].function":["loadItems","saveItems"]},
    [org]:{"application.platform":["web"]}
  }));
  await new Promise(resolve=>server.close(resolve));
  server=await startIngestion({engine,sqlitePath,connectionString,certPath:cert,keyPath:tlsKey,privacyCatalogPath:catalog,port:0});
  async function storedAfterSend(id,type,fn) {
    const listed=structuredClone(envelope); listed.events[0].event_id=id; Object.assign(listed.events[0].payload,{type,frames:[{function:fn,file:"unlisted.js",line:1}]});
    assert.equal((await send(Buffer.from(JSON.stringify(listed)))).body.results[0].status,"accepted");
    const [row]=await run("SELECT e.sdk_name,p.body FROM events e JOIN event_payloads p ON p.project_id=e.project_id AND p.event_id=e.event_id WHERE e.event_id=$1",[id]);
    assert.equal(row.sdk_name,"synthetic");
    return JSON.parse(row.body);
  }
  const one=await storedAfterSend("00000000-0000-4000-8000-000000000015","ExampleError","loadItems");
  const two=await storedAfterSend("00000000-0000-4000-8000-000000000016","OtherError","saveItems");
  assert.deepEqual([one.payload.type,two.payload.type],["ExampleError","OtherError"]);
  assert.deepEqual([one.payload.frames[0].function,two.payload.frames[0].function],["loadItems","saveItems"]);
  assert.equal(one.application.id,"example.test");
  // Unlisted values, free text and another project's vocabulary stay closed.
  assert.deepEqual([one.application.platform,one.payload.frames[0].file,one.payload.message],["[redacted]","[redacted]","[redacted]"]);
  // The event stored before the catalog change keeps its original redacted form.
  assert.equal((await send(body)).body.results[0].code,"id_conflict");
  assert.equal(JSON.parse((await run("SELECT body FROM event_payloads WHERE event_id=$1",[envelope.events[0].event_id]))[0].body).payload.type,"[redacted]");
  const storage=await openStorage({engine,sqlitePath,connectionString});
  try {
    const scope=await storage.resolve(secret);
    await run("UPDATE credentials SET revoked_at=$1 WHERE credential_id=$2",[Date.now()*1000,key]);
    const late=structuredClone(envelope.events[0]); late.event_id="00000000-0000-4000-8000-000000000014";
    await assert.rejects(async()=>storage.commit(scope,filterForPersistence(late)));
    assert.equal(Number((await run("SELECT COUNT(*) AS n FROM events WHERE event_id=$1",[late.event_id]))[0].n),0);
  } finally { await storage.close(); }
  assert.equal((await send(body)).status,401);
  const probe=path=>new Promise((resolve,reject)=>{
    const req=request({host:"127.0.0.1",port:server.address().port,path,rejectUnauthorized:false},res=>{res.resume();res.on("end",()=>resolve(res.statusCode));});
    req.on("error",reject); req.end();
  });
  const expire=()=>new Promise(resolve=>setTimeout(resolve,1100));
  assert.deepEqual([await probe("/health/live"),await probe("/health/ready")],[200,200]);
  await run("INSERT INTO schema_migrations VALUES($1,$2)",[names.length+1,"unknown"]);
  await expire();
  assert.deepEqual([await probe("/health/live"),await probe("/health/ready")],[200,503]);
  await run("DELETE FROM schema_migrations WHERE version=$1",[names.length+1]);
  await expire();
  assert.equal(await probe("/health/ready"),200);
  if (pgCtl) {
    // Losing the database makes the server unready without ending it.
    await client.end(); client=undefined;
    pgCtl("stop","-m","fast"); pgCtl=undefined;
    await expire();
    assert.deepEqual([await probe("/health/live"),await probe("/health/ready")],[200,503]);
  }
});

test("ingestion rejects an invalid privacy catalog before opening storage", async t => {
  const dir=await mkdtemp("/tmp/argos-catalog-"); t.after(()=>rm(dir,{recursive:true,force:true}));
  const file=join(dir,"privacy.json"), pem=join(dir,"unused.pem"); await writeFile(pem,"");
  const start=()=>startIngestion({engine:"sqlite3",sqlitePath:join(dir,"absent.db"),certPath:pem,keyPath:pem,privacyCatalogPath:file});
  const rejected={message:/^invalid privacy catalog: /};
  await assert.rejects(start,rejected);
  for (const text of ["{", "[]", "null", '{"alpha":{}}', `{"${project}":[]}`, `{"${project}":null}`,
    `{"${project}":{"payload.tpye":["ExampleError"]}}`, `{"${project}":{"payload.message":["text"]}}`,
    `{"${project}":{"payload.type":"ExampleError"}}`, `{"${project}":{"payload.type":[1]}}`,
    JSON.stringify({[project]:{"payload.type":Array(101).fill("x")}})]) {
    await writeFile(file,text); await assert.rejects(start,rejected,text);
  }
});

test("ingestion allows only listed web origins", async () => {
  for (const invalid of ["*", "https://app.example.test/", "https://app.example.test/path", "http://app.example.test", "null", "app.example.test", "https://*.example.test:443"]) {
    assert.throws(() => parseOrigins(invalid), /^Error: invalid ingestion origins: /, invalid);
  }
  const origins = parseOrigins(" https://app.example.test , http://localhost:3000,");
  assert.deepEqual([...origins], ["https://app.example.test", "http://localhost:3000"]);
  let resolved = 0;
  const storage = { resolve: async () => { resolved++; return null; }, commit: () => { throw Error("unexpected"); } };
  async function call(handler, method, origin, extra = {}) {
    const req = Readable.from([]); req.socket = { encrypted: true }; req.method = method; req.url = "/api/ingest/v1/envelopes";
    req.headers = { ...(origin ? { origin } : {}), authorization: "Bearer argos_ingest_test", ...extra };
    req.rawHeaders = Object.entries(req.headers).flat();
    const res = new EventEmitter(); res.headersSent = false; res.headers = {};
    res.setHeader = (name, value) => { res.headers[name] = value; };
    res.writeHead = (status, headers) => { res.status = status; Object.assign(res.headers, headers); res.headersSent = true; };
    res.end = () => {};
    await handler(req, res);
    return res;
  }
  const handler = createIngestionHandler(storage, new Map(), origins);
  const preflight = { "access-control-request-method": "POST" };
  const allowed = await call(handler, "OPTIONS", "https://app.example.test", preflight);
  assert.deepEqual([allowed.status, allowed.headers["access-control-allow-origin"], allowed.headers["access-control-allow-methods"], resolved], [204, "https://app.example.test", "POST", 0]);
  assert.equal(allowed.headers["access-control-allow-credentials"], undefined);
  const posted = await call(handler, "POST", "http://localhost:3000");
  assert.deepEqual([posted.status, posted.headers["access-control-allow-origin"], posted.headers.vary], [401, "http://localhost:3000", "Origin"]);
  for (const refused of [await call(handler, "OPTIONS", "https://evil.example.test", preflight), await call(createIngestionHandler(storage), "OPTIONS", "https://app.example.test", preflight)]) {
    assert.equal(refused.status, 405);
    assert.equal(refused.headers["access-control-allow-origin"], undefined);
  }
  assert.equal((await call(handler, "POST", "https://evil.example.test")).headers["access-control-allow-origin"], undefined);
});

test("ingestion limits each key and repeated bad keys", async () => {
  let time = 0;
  const bucket = createLimiter({ rate: 2, burst: 2 }, () => time);
  assert.deepEqual([bucket.take("a"), bucket.take("a"), bucket.take("a"), bucket.blocked("a"), bucket.take("b")], [0, 0, 1, 1, 0]);
  time = 500;
  assert.deepEqual([bucket.blocked("a"), bucket.take("a"), bucket.take("a")], [0, 0, 1]);
  assert.deepEqual([limitsFrom(undefined), limitsFrom("0"), limitsFrom("5").key], [defaultLimits, {}, { rate: 5, burst: 10 }]);
  for (const invalid of ["-1", "1.5", "many"]) assert.throws(() => limitsFrom(invalid));
  let lookups = 0;
  const storage = { resolve: async key => { lookups++; return key === "argos_ingest_good" ? { project_id: "p", credential_id: "c" } : null; }, commit: () => "committed" };
  const handler = createIngestionHandler(storage, new Map(), new Set(), { key: { rate: 0.001, burst: 1 }, rejected: { rate: 0.001, burst: 2 } });
  async function call(key, remoteAddress) {
    const req = Readable.from([]); req.socket = { encrypted: true, remoteAddress }; req.method = "POST"; req.url = "/api/ingest/v1/envelopes";
    req.headers = { authorization: "Bearer " + key }; req.rawHeaders = ["Authorization", req.headers.authorization];
    const res = new EventEmitter(); res.headersSent = false; res.headers = {};
    res.setHeader = (name, value) => { res.headers[name] = value; };
    res.writeHead = status => { res.status = status; res.headersSent = true; }; res.end = () => {};
    await handler(req, res);
    return res;
  }
  assert.deepEqual([(await call("argos_ingest_good", "a")).status, (await call("argos_ingest_good", "a")).status], [415, 429]);
  assert.deepEqual([(await call("bad", "b")).status, (await call("bad", "b")).status], [401, 401]);
  const before = lookups, refused = await call("bad", "b");
  assert.deepEqual([refused.status, lookups], [429, before]);
  assert.ok(Number(refused.headers["retry-after"]) > 0);
  assert.equal((await call("bad", "c")).status, 401);
});

test("ingestion bounds simultaneous requests before database resolution", async () => {
  let release;
  const wait = new Promise(resolve => { release=resolve; });
  const handler=createIngestionHandler({resolve:async()=>{await wait;return null;},commit:()=>{throw Error("unexpected");}});
  const responses=[];
  function call() {
    const req=Readable.from([]); req.socket={encrypted:true}; req.method="POST"; req.url="/api/ingest/v1/envelopes";
    req.rawHeaders=["Authorization","Bearer argos_ingest_test"]; req.headers={authorization:"Bearer argos_ingest_test"};
    const res=new EventEmitter(); res.headersSent=false; res.setHeader=()=>{}; res.writeHead=(status)=>{res.status=status;res.headersSent=true;}; res.end=()=>{};
    responses.push(res); return handler(req,res);
  }
  const pending=Array.from({length:16},call); await call();
  assert.equal(responses[16].status,503); release(); await Promise.all(pending);
  assert(responses.slice(0,16).every(res=>res.status===401));
});
