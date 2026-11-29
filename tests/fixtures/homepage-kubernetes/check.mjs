import assert from "node:assert/strict";
import fs from "node:fs";
import http from "node:http";
import crypto from "node:crypto";

const [namespace, webNamespace, icon] = process.argv.slice(2);
const domain = process.env.HOMEPAGE_VAR_MYDOMAIN;
assert.equal(domain, `${namespace}.invalid`);
const request = (host, port, path) => new Promise((resolve, reject) => {
  const req = http.get({
    host, port, path,
    headers: { host: `home.${domain}` },
    timeout: 15000,
  }, (response) => {
    const chunks = [];
    response.on("data", (chunk) => chunks.push(chunk));
    response.on("end", () => resolve({
      status: response.statusCode, body: Buffer.concat(chunks),
    }));
  });
  req.on("error", reject);
  req.on("timeout", () => req.destroy(new Error("request timeout")));
});
const local = async (path) => {
  const response = await request("127.0.0.1", 3000, path);
  assert.equal(response.status, 200);
  return response.body;
};
const groups = JSON.parse(await local("/api/services"));
const entries = groups.flatMap((group) => group.services ?? []);
const service = entries.find((entry) => entry.href === `https://httpbin.${domain}/`);
assert.ok(service, "generated httpbin discovery entry missing");
assert.equal(service.namespace, webNamespace);
assert.equal(service.podSelector,
  `app.kubernetes.io/instance=httpbin,app.kubernetes.io/name=${webNamespace}`);
const statusPath = `/api/kubernetes/status/${webNamespace}/${service.app}?podSelector=${encodeURIComponent(service.podSelector)}`;
assert.equal(JSON.parse(await local(statusPath)).status, "running");
await local("/");
const hash = (bytes) => crypto.createHash("sha256").update(bytes).digest("hex");
for (const [url, filename] of [
  ["/images/background.jpg", "/app/public/images/background.jpg"],
  [`/icons/${icon}`, `/app/public/icons/${icon}`],
]) {
  assert.equal(hash(await local(url)), hash(fs.readFileSync(filename)));
}
for (const directory of ["/app/public/icons", "/app/public/images"]) {
  let denied = false;
  try { fs.accessSync(directory, fs.constants.W_OK); } catch { denied = true; }
  assert.ok(denied, `${directory} unexpectedly writable`);
}
assert.equal(fs.readFileSync("/app/config/docker.yaml", "utf8").trim(), "{}");
assert.match(fs.readFileSync("/proc/1/attr/current", "utf8"), /\(enforce\)/);
console.log(JSON.stringify({
  discovery: true, podStatus: "running", http: 200,
  backgroundHashMatches: true, iconHashMatches: true,
  assetsWriteDenied: true, dockerDisabled: true, appArmorEnforced: true,
}));
