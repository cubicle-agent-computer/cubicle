// Cubicle TypeScript SDK: give an agent its own sandboxed computer. No dependencies
// (global fetch). Erasable syntax only, so Node 22.6+ runs it directly.
//
//   import { Client } from "./index.ts";
//   const sbx = await new Client({ url, apiKey }).create({ allow: ["registry.npmjs.org"] });
//   console.log((await sbx.exec("node -v")).stdout);
//   console.log((await sbx.receipt({ claim: "All tests pass" })).text);
//   await sbx.destroy();

export const VERSION = "0.13.0";

export class CubicleError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(`${status}: ${message}`);
    this.status = status;
  }
}

export interface ExecResult {
  stdout: string;
  stderr: string;
  exit_code: number;
  duration_ms: number;
}

export type Verdict = "VERIFIED" | "UNVERIFIED" | "FLAGGED";

export interface Receipt {
  verdict: Verdict;
  reasons: string[];
  text: string;
  data: Record<string, unknown>;
}

export interface CreateOptions {
  allow?: string[];
  mode?: "enforce" | "learn";
  secrets?: Record<string, string>; // NAME -> host
}

export interface Manifest {
  version: number;
  workdir: string;
  checks: { name: string; run: string }[];
}

type Query = Record<string, string | undefined>;

export class Client {
  url: string;
  apiKey: string;

  constructor(opts: { url?: string; apiKey?: string } = {}) {
    const env = (globalThis as any).process?.env ?? {};
    this.url = (opts.url ?? env.CUBICLE_URL ?? "http://127.0.0.1:8787").replace(/\/$/, "");
    this.apiKey = opts.apiKey ?? env.CUBICLE_API_KEY ?? "";
  }

  async call(method: string, path: string, body?: BodyInit, query?: Query): Promise<Response> {
    const q = query ? Object.entries(query).filter(([, v]) => v) : [];
    const qs = q.length ? "?" + new URLSearchParams(q as [string, string][]).toString() : "";
    const r = await fetch(this.url + path + qs, { method, body, headers: { "X-API-Key": this.apiKey } });
    if (!r.ok) {
      let msg = await r.text();
      try {
        msg = JSON.parse(msg).error ?? msg;
      } catch {}
      throw new CubicleError(r.status, msg);
    }
    return r;
  }

  async create(opts: CreateOptions = {}): Promise<Sandbox> {
    const body = {
      mode: opts.mode ?? "enforce",
      allow: opts.allow ?? [],
      secrets: Object.entries(opts.secrets ?? {}).map(([name, host]) => ({ name, host })),
    };
    const d = await (await this.call("POST", "/sandboxes", JSON.stringify(body))).json();
    return new Sandbox(this, d.id, d.secrets ?? {});
  }

  sandbox(id: string): Sandbox {
    return new Sandbox(this, id, {});
  }

  async publicKey(): Promise<string> {
    return (await this.call("GET", "/receipt-key.pem")).text();
  }
}

export class Sandbox {
  client: Client;
  id: string;
  placeholders: Record<string, string>;

  constructor(client: Client, id: string, placeholders: Record<string, string>) {
    this.client = client;
    this.id = id;
    this.placeholders = placeholders;
  }

  private p(suffix = ""): string {
    return "/sandboxes/" + encodeURIComponent(this.id) + suffix;
  }

  async exec(cmd: string, timeoutS = 60): Promise<ExecResult> {
    return (await this.client.call("POST", this.p("/exec"), JSON.stringify({ cmd, timeout_s: timeoutS }))).json();
  }

  async writeFile(path: string, content: string | Uint8Array): Promise<void> {
    await this.client.call("PUT", this.p("/files"), content as BodyInit, { path });
  }

  async readFile(path: string): Promise<string> {
    return (await this.client.call("GET", this.p("/files"), undefined, { path })).text();
  }

  async receipt(opts: { claim?: string } = {}): Promise<Receipt> {
    // One request: verdict and text come from the same read of the audit log.
    const b = await (await this.client.call("GET", this.p("/receipt"), undefined, { claim: opts.claim, format: "bundle" })).json();
    let d = b.receipt, text: string = b.text;
    if (d === undefined) {
      // An API older than v0.25.1 answers with the plain receipt.
      d = b;
      text = await (await this.client.call("GET", this.p("/receipt"), undefined, { claim: opts.claim, format: "text" })).text();
    }
    return { verdict: d.Verdict, reasons: d.Reasons ?? [], text, data: d };
  }

  async signedReceipt(opts: { claim?: string } = {}): Promise<Record<string, unknown>> {
    return (await this.client.call("GET", this.p("/receipt"), undefined, { claim: opts.claim, format: "signed" })).json();
  }

  async accept(manifest: Manifest, opts: { claim?: string } = {}): Promise<Receipt> {
    const d = await (await this.client.call("POST", this.p("/accept"), JSON.stringify(manifest), { claim: opts.claim })).json();
    return { verdict: d.Verdict, reasons: d.Reasons ?? [], text: "", data: d };
  }

  async policy(): Promise<{ allow: string[] }> {
    return (await this.client.call("GET", this.p("/policy"))).json();
  }

  async revoke(): Promise<{ network_cut_ms: number; killed_ms: number; connections_closed: number }> {
    return (await this.client.call("POST", this.p("/revoke"))).json();
  }

  async destroy(): Promise<void> {
    await this.client.call("DELETE", this.p());
  }
}
