export type OAuthLoginResult = {
  code?: string;
  error?: string;
};

export type OAuthCallbackLocation = Pick<Location, "hash" | "search">;

export type PendingOAuthLogin = {
  baseURL: string;
  codeVerifier: string;
};

export type OAuthLoginStorage = Pick<Storage, "getItem" | "removeItem" | "setItem">;

type OAuthCrypto = Pick<Crypto, "getRandomValues"> & Partial<Pick<Crypto, "subtle">>;

const oauthCodeVerifierBytes = 32;

export function parseOAuthLoginResult(location: OAuthCallbackLocation): OAuthLoginResult | null {
  const params = new URLSearchParams(location.hash.replace(/^#/, ""));
  const code = params.get("oauth_code")?.trim() ?? "";
  const error = params.get("oauth_error")?.trim() ?? "";
  return code || error ? { code, error } : null;
}

export type PendingOAuthLoginResult =
  | { status: "none" }
  | { status: "unexpected" }
  | { status: "ready"; baseURL: string; codeVerifier: string; result: OAuthLoginResult };

export function resolvePendingOAuthLoginResult(
  location: OAuthCallbackLocation,
  pendingLogin: PendingOAuthLogin | null,
): PendingOAuthLoginResult {
  const result = parseOAuthLoginResult(location);
  if (!result) return { status: "none" };
  const baseURL = pendingLogin?.baseURL.trim() ?? "";
  const codeVerifier = pendingLogin?.codeVerifier.trim() ?? "";
  if (!baseURL || !isOAuthCodeVerifier(codeVerifier)) return { status: "unexpected" };
  return { status: "ready", baseURL, codeVerifier, result };
}

export function readPendingOAuthLoginState(storageKey: string, storage: OAuthLoginStorage): PendingOAuthLogin | null {
  const raw = storage.getItem(storageKey);
  if (!raw) return null;
  try {
    const parsed = JSON.parse(raw) as PendingOAuthLogin;
    if (!parsed.baseURL?.trim() || !isOAuthCodeVerifier(parsed.codeVerifier)) {
      storage.removeItem(storageKey);
      return null;
    }
    return parsed;
  } catch {
    storage.removeItem(storageKey);
    return null;
  }
}

export function savePendingOAuthLoginState(storageKey: string, pending: PendingOAuthLogin, storage: OAuthLoginStorage) {
  if (!pending.baseURL.trim() || !isOAuthCodeVerifier(pending.codeVerifier)) {
    throw new Error("Invalid pending OAuth login state");
  }
  storage.setItem(storageKey, JSON.stringify(pending));
}

export async function createOAuthLoginPKCE(cryptoProvider: OAuthCrypto = globalThis.crypto): Promise<{ codeVerifier: string; codeChallenge: string }> {
  if (!cryptoProvider?.getRandomValues) {
    throw new Error("Secure random values are unavailable");
  }
  const random = new Uint8Array(oauthCodeVerifierBytes);
  cryptoProvider.getRandomValues(random);
  const codeVerifier = base64URLEncode(random);
  const codeChallenge = await oauthCodeChallenge(codeVerifier, cryptoProvider);
  return { codeVerifier, codeChallenge };
}

export function oauthLoginStartErrorMessage(error: unknown) {
  if (error instanceof Error && error.message === "Web Crypto is unavailable") {
    return "安全登录需要 HTTPS；请联系管理员为控制台配置 HTTPS 后重试。";
  }
  return "OAuth 登录失败";
}

export async function oauthCodeChallenge(codeVerifier: string, cryptoProvider: OAuthCrypto = globalThis.crypto): Promise<string> {
  if (!isOAuthCodeVerifier(codeVerifier)) {
    throw new Error("Invalid OAuth code verifier");
  }
  const input = new TextEncoder().encode(codeVerifier);
  const digest = cryptoProvider?.subtle
    ? new Uint8Array(await cryptoProvider.subtle.digest("SHA-256", input))
    : sha256(input);
  return base64URLEncode(digest);
}

export function buildOAuthLoginStartURL(
  baseURL: string,
  providerID: string,
  returnURL: string,
  codeChallenge?: string,
): string {
  const target = new URL(`${baseURL.replace(/\/$/, "")}/api/admin/auth/oauth/start`);
  target.searchParams.set("id", providerID);
  target.searchParams.set("return_url", returnURL);
  if (codeChallenge) {
    target.searchParams.set("code_challenge", codeChallenge);
    target.searchParams.set("code_challenge_method", "S256");
  }
  return target.toString();
}

function isOAuthCodeVerifier(value: string | undefined): value is string {
  return Boolean(value && value.length >= 43 && value.length <= 128 && /^[A-Za-z0-9._~-]+$/.test(value));
}

function base64URLEncode(value: Uint8Array): string {
  let binary = "";
  for (const byte of value) binary += String.fromCharCode(byte);
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function sha256(input: Uint8Array): Uint8Array {
  const roundConstants = [
    0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
    0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
    0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
    0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
    0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
    0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
    0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
    0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
  ];
  const initialHash = [
    0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a,
    0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19,
  ];
  const paddedLength = Math.ceil((input.length + 9) / 64) * 64;
  const padded = new Uint8Array(paddedLength);
  padded.set(input);
  padded[input.length] = 0x80;
  const bitLength = input.length * 8;
  padded[padded.length - 4] = (bitLength >>> 24) & 0xff;
  padded[padded.length - 3] = (bitLength >>> 16) & 0xff;
  padded[padded.length - 2] = (bitLength >>> 8) & 0xff;
  padded[padded.length - 1] = bitLength & 0xff;

  const hash = new Uint32Array(initialHash);
  const schedule = new Uint32Array(64);
  for (let blockOffset = 0; blockOffset < padded.length; blockOffset += 64) {
    for (let wordIndex = 0; wordIndex < 16; wordIndex += 1) {
      const offset = blockOffset + wordIndex * 4;
      schedule[wordIndex] = (padded[offset] << 24) | (padded[offset + 1] << 16) | (padded[offset + 2] << 8) | padded[offset + 3];
    }
    for (let wordIndex = 16; wordIndex < 64; wordIndex += 1) {
      const previous15 = schedule[wordIndex - 15];
      const previous2 = schedule[wordIndex - 2];
      const smallSigma0 = rotateRight(previous15, 7) ^ rotateRight(previous15, 18) ^ (previous15 >>> 3);
      const smallSigma1 = rotateRight(previous2, 17) ^ rotateRight(previous2, 19) ^ (previous2 >>> 10);
      schedule[wordIndex] = (schedule[wordIndex - 16] + smallSigma0 + schedule[wordIndex - 7] + smallSigma1) >>> 0;
    }

    let stateA = hash[0];
    let stateB = hash[1];
    let stateC = hash[2];
    let stateD = hash[3];
    let stateE = hash[4];
    let stateF = hash[5];
    let stateG = hash[6];
    let stateH = hash[7];
    for (let wordIndex = 0; wordIndex < 64; wordIndex += 1) {
      const bigSigma1 = rotateRight(stateE, 6) ^ rotateRight(stateE, 11) ^ rotateRight(stateE, 25);
      const choice = (stateE & stateF) ^ (~stateE & stateG);
      const temporary1 = (stateH + bigSigma1 + choice + roundConstants[wordIndex] + schedule[wordIndex]) >>> 0;
      const bigSigma0 = rotateRight(stateA, 2) ^ rotateRight(stateA, 13) ^ rotateRight(stateA, 22);
      const majority = (stateA & stateB) ^ (stateA & stateC) ^ (stateB & stateC);
      const temporary2 = (bigSigma0 + majority) >>> 0;
      stateH = stateG;
      stateG = stateF;
      stateF = stateE;
      stateE = (stateD + temporary1) >>> 0;
      stateD = stateC;
      stateC = stateB;
      stateB = stateA;
      stateA = (temporary1 + temporary2) >>> 0;
    }
    hash[0] = (hash[0] + stateA) >>> 0;
    hash[1] = (hash[1] + stateB) >>> 0;
    hash[2] = (hash[2] + stateC) >>> 0;
    hash[3] = (hash[3] + stateD) >>> 0;
    hash[4] = (hash[4] + stateE) >>> 0;
    hash[5] = (hash[5] + stateF) >>> 0;
    hash[6] = (hash[6] + stateG) >>> 0;
    hash[7] = (hash[7] + stateH) >>> 0;
  }

  const output = new Uint8Array(32);
  for (let wordIndex = 0; wordIndex < hash.length; wordIndex += 1) {
    output[wordIndex * 4] = hash[wordIndex] >>> 24;
    output[wordIndex * 4 + 1] = hash[wordIndex] >>> 16;
    output[wordIndex * 4 + 2] = hash[wordIndex] >>> 8;
    output[wordIndex * 4 + 3] = hash[wordIndex];
  }
  return output;
}

function rotateRight(value: number, bits: number): number {
  return (value >>> bits) | (value << (32 - bits));
}

export type OAuthExchangeHTTPResult = {
  ok: boolean;
  status: number;
  body: string;
};

type OAuthFetch = (input: string | URL | Request, init?: RequestInit) => Promise<Response>;

let lastExchange: { key: string; request: Promise<OAuthExchangeHTTPResult> } | null = null;

export function exchangeOAuthLoginCode(
  baseURL: string,
  code: string,
  codeVerifier: string,
  fetcher: OAuthFetch = fetch,
): Promise<OAuthExchangeHTTPResult> {
  const normalizedBaseURL = baseURL.replace(/\/$/, "");
  const key = `${normalizedBaseURL}\n${code}\n${codeVerifier}`;
  if (lastExchange?.key === key) return lastExchange.request;

  const request = fetcher(`${normalizedBaseURL}/api/admin/auth/oauth/exchange`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ code, code_verifier: codeVerifier }),
  }).then(async (response) => ({
    ok: response.ok,
    status: response.status,
    body: await response.text(),
  }));
  lastExchange = { key, request };
  return request;
}
