import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

async function nginxConfig() {
  return readFile(new URL("../deploy/nginx.single-instance.conf", import.meta.url), "utf8");
}

function upstreamLocations(config) {
  return [...config.matchAll(/location (?:~ [^\n]+|\/) \{([\s\S]*?)\n    \}/g)]
    .map((match) => match[1]);
}

test("the single-instance proxy routes OAuth and gateway endpoints without rewriting their URI", async () => {
  const config = await nginxConfig();
  const route = config.match(/location ~ (\S+) \{/);
  assert.ok(route);
  const backendPath = new RegExp(route[1]);
  for (const path of [
    "/api/admin/auth/oauth/start",
    "/api/admin/auth/oauth/callback",
    "/v1/chat/completions",
    "/v1beta/models",
    "/docs",
    "/openapi.json",
    "/openapi.yaml",
    "/healthz",
    "/readyz",
    "/livez",
  ]) {
    assert.match(path, backendPath);
  }
  for (const path of ["/", "/_next/static/app.js", "/apiary", "/docs-page"]) {
    assert.doesNotMatch(path, backendPath);
  }
  const [backend, frontend] = upstreamLocations(config);
  assert.match(backend, /set \$tokenhub_backend http:\/\/tokenhub-backend:8080;/);
  assert.match(backend, /proxy_pass \$tokenhub_backend;/);
  assert.match(frontend, /set \$tokenhub_frontend http:\/\/tokenhub-backend:3000;/);
  assert.match(frontend, /proxy_pass \$tokenhub_frontend;/);
  assert.doesNotMatch(config, /\brewrite\b|proxy_set_header Cookie|proxy_hide_header Set-Cookie/);
  assert.match(config, /resolver 127\.0\.0\.11 valid=5s ipv6=off;/);
});

test("the single-instance proxy preserves the external port and overwrites untrusted forwarding headers", async () => {
  const config = await nginxConfig();
  const locations = upstreamLocations(config);
  assert.equal(locations.length, 2);
  for (const location of locations) {
    assert.match(location, /proxy_set_header Host \$http_host;/);
    assert.match(location, /proxy_set_header X-Forwarded-Host \$http_host;/);
    assert.match(location, /proxy_set_header X-Forwarded-For \$remote_addr;/);
    assert.match(location, /proxy_set_header X-Forwarded-Proto \$scheme;/);
  }
  assert.doesNotMatch(config, /\$proxy_add_x_forwarded_for|\$http_x_forwarded_/i);
  assert.doesNotMatch(config, /listen .*ssl|return 30[1278] https:/);
});

test("the single-instance proxy keeps OAuth query parameters out of access logs", async () => {
  const config = await nginxConfig();
  assert.match(config, /log_format tokenhub_safe [^;]*\$uri[^;]*;/);
  assert.match(config, /access_log \/var\/log\/nginx\/access\.log tokenhub_safe;/);
  assert.doesNotMatch(config, /\$request\b|\$request_uri|\$args|\$query_string/);
});

test("the single-instance Compose overlay gives the frontend port to nginx without changing backend storage", async () => {
  const compose = await readFile(new URL("../deploy/docker-compose.nginx.yml", import.meta.url), "utf8");
  const backend = compose.match(/  tokenhub-backend:([\s\S]*?)\n  tokenhub-nginx:/);
  assert.ok(backend);
  assert.match(backend[1], /ports: !override\s+- "\$\{TOKENHUB_BACKEND_PORT:-8080\}:8080"/);
  assert.doesNotMatch(backend[1], /:3000|volumes:|networks:|environment:/);
  assert.match(compose, /image: nginx:1\.27-alpine/);
  assert.match(compose, /"\$\{TOKENHUB_FRONTEND_PORT:-3000\}:8080"/);
  assert.match(compose, /\.\/nginx\.single-instance\.conf:\/etc\/nginx\/templates\/default\.conf\.template:ro/);
  assert.match(compose, /condition: service_healthy/);
  assert.match(compose, /\/gateway-healthz/);
});
