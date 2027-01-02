// A muster-server with the mirror plugin on and a FAKE mirrored host attached:
// the real muster-mirror binary built with `-tags e2emirror`, whose tmux is
// played by files this suite writes (internal/cmd/host's e2e fakes). Everything
// between the host and the page — the tunnel, the hub, the sockets — is real.
//
// ONE copy: every spec that runs a fake host goes through here (pins, mirrored,
// mirror-chat, and the specs written with it). Three private copies of it
// had grown before it existed.
import { execFileSync, spawn, ChildProcess } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { Page } from '@playwright/test';
import { expect } from './fixtures';
import { binDir, dsn, repoRoot, versionTerm } from './env';
import { serverBinary, startServer, Running } from './server';
import { signIn } from './signin';

export const mirrorBin = path.join(binDir, 'muster-mirror-e2e');

// A Claude Code transcript record, as the CLI writes it.
const rec = (o: object) => JSON.stringify(o) + '\n';
export const cc = {
  prompt: (t: string) => rec({ type: 'user', promptId: 'p', origin: { kind: 'human' }, message: { role: 'user', content: t } }),
  reply: (t: string) => rec({ type: 'assistant', message: { content: [{ type: 'text', text: t }] } }),
  toolUse: (id: string, name: string, input: object) => rec({ type: 'assistant', message: { content: [{ type: 'tool_use', id, name, input }] } }),
  toolResult: (id: string, out: string, isError = false) =>
    rec({ type: 'user', promptId: 'p', message: { content: [{ type: 'tool_result', tool_use_id: id, content: out, is_error: isError }] } }),
  taskNotice: (status: string, summary: string) =>
    rec({
      type: 'user',
      promptId: 'p',
      origin: { kind: 'task-notification' },
      message: { role: 'user', content: `<task-notification>\n<task-id>t1</task-id>\n<status>${status}</status>\n<summary>${summary}</summary>\n</task-notification>` },
    }),
};

export class MirrorRig {
  readonly origin: string;
  readonly host: string;
  readonly dir = fs.mkdtempSync(path.join(os.tmpdir(), 'muster-e2e-rig-'));
  server?: Running;
  proc?: ChildProcess;
  log = '';
  private token = '';

  // decimalHost names the host with a DECIMAL timestamp, so it carries no
  // letter a search spec types; the default is the shorter base-36 one the
  // layout specs were written against.
  constructor(readonly port: number, hostPrefix: string, private readonly serverEnv: Record<string, string> = {}, opts: { decimalHost?: boolean } = {}) {
    this.origin = `http://localhost:${port}`;
    this.host = hostPrefix + '-' + (opts.decimalHost ? String(Date.now()) : Date.now().toString(36));
  }

  // running is whether the fake host process is up.
  running(): boolean {
    return !!this.proc && this.proc.exitCode === null;
  }

  async start(): Promise<void> {
    execFileSync('go', ['build', '-tags', 'e2emirror', '-o', mirrorBin, './cmd/muster-mirror'], { cwd: repoRoot, stdio: 'inherit' });
    this.server = await startServer(versionTerm, this.port, {
      MUSTER_MIRROR: '1',
      MUSTER_AGENT_PROVISIONER: 'noop',
      MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
      MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
      ...this.serverEnv,
    });
    this.token = execFileSync(serverBinary(versionTerm), ['mirror', 'token', 'create', this.host], { env: { ...process.env, DATABASE_URL: dsn } })
      .toString()
      .trim();
    expect(this.token.startsWith('mmt_'), 'a mirror token was minted').toBe(true);
  }

  // tokenFile is a file holding the host's token (MUSTER_MIRROR_TOKEN_FILE): what a
  // hook of this host reads it from.
  tokenFile(): string {
    const p = path.join(this.dir, 'token');
    fs.writeFileSync(p, this.token, { mode: 0o600 });
    return p;
  }

  // transcript writes a Claude Code transcript file and returns its path.
  transcript(body: string, name = 'session'): string {
    const p = path.join(this.dir, `${name}-${Date.now().toString(36)}.jsonl`);
    fs.writeFileSync(p, body);
    return p;
  }

  // host (re)starts the fake host with the given fake-tmux environment
  // (MUSTER_MIRROR_E2E_SESSIONS, _CLAUDE, _WINDOWS_FILE, …).
  async startHost(env: NodeJS.ProcessEnv): Promise<void> {
    await this.stopHost();
    this.log = '';
    this.proc = spawn(mirrorBin, [], {
      env: {
        ...process.env,
        MUSTER_MIRROR_URL: this.origin,
        MUSTER_MIRROR_ALLOW_HTTP: '1',
        MUSTER_MIRROR_TOKEN: this.token,
        MUSTER_MIRROR_HOST: this.host,
        ...env,
      },
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    this.proc.stdout?.on('data', (d) => (this.log += d));
    this.proc.stderr?.on('data', (d) => (this.log += d));
  }

  async stopHost(): Promise<void> {
    if (!this.proc || this.proc.exitCode !== null) return;
    const done = new Promise((r) => this.proc!.once('exit', r));
    this.proc.kill('SIGTERM');
    await done;
  }

  // extraHost connects ANOTHER fake host to the same server, under its own
  // name and token, for a spec that needs several hosts at once; stop() stops
  // it with the rest. It returns a stop function of its own.
  private extras: ChildProcess[] = [];
  extraHost(name: string, env: NodeJS.ProcessEnv): () => Promise<void> {
    const token = execFileSync(serverBinary(versionTerm), ['mirror', 'token', 'create', name], { env: { ...process.env, DATABASE_URL: dsn } })
      .toString()
      .trim();
    expect(token.startsWith('mmt_'), 'a mirror token was minted').toBe(true);
    const p = spawn(mirrorBin, [], {
      env: { ...process.env, MUSTER_MIRROR_URL: this.origin, MUSTER_MIRROR_ALLOW_HTTP: '1', MUSTER_MIRROR_TOKEN: token, MUSTER_MIRROR_HOST: name, ...env },
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    p.stdout?.on('data', (d) => (this.log += d));
    p.stderr?.on('data', (d) => (this.log += d));
    this.extras.push(p);
    return async () => {
      if (p.exitCode !== null || p.signalCode !== null) return;
      const done = new Promise((r) => p.once('exit', r));
      p.kill('SIGTERM');
      await done;
    };
  }

  async stop(): Promise<void> {
    for (const p of this.extras) {
      if (p.exitCode === null && p.signalCode === null) {
        const done = new Promise((r) => p.once('exit', r));
        p.kill('SIGTERM');
        await done;
      }
    }
    await this.stopHost();
    await this.server?.stop();
    fs.rmSync(this.dir, { recursive: true, force: true });
  }

  // login signs the page's context in to this rig's server (lib/signin.ts: the
  // form once, the session it earned after that).
  async login(page: Page): Promise<void> {
    await signIn(page, this.origin);
  }

  // waitListed waits until the host's sessions are listed (the tunnel is up
  // and has reported), with the host's log in the failure: until `needle`
  // matches a mirrored entry of the sidebar's list (GET /ui/nav/agents — the
  // Agents list page this read is retired) that is ONLINE. needle is either a
  // plain substring of the entry's row markup (a session name, a label) or
  // one of two spellings kept from the retired list's card attributes:
  // 'data-mirror-claude' (the row opens a rendered view: a Claude Code or an
  // opencode window) and 'data-f-session="<name>"' (the row's address names
  // that tmux session).
  //
  // 🔴 A MATCH ANYWHERE ON THE LIST IS NOT READINESS. The server keeps a
  // stopped host's last list, drawn offline (mirror.Hub's offlineRetention),
  // so after a host RESTART — startHost stops the previous one — the old
  // host's offline row already carries every session name. A bare
  // `includes(needle)` passed on it before the new host had connected, and the
  // view the spec opened next redirected to the terminal (handleMirrorViewPage:
  // an offline entry has no rendered view): telemetry.spec's "#mv-log not found".
  //
  // The list is parsed here, not in the page: a page mid-navigation throws
  // from evaluate, and expect.poll does not retry a throw.
  async waitListed(page: Page, needle: string): Promise<void> {
    let last = '';
    await expect
      .poll(
        async () => {
          const html = await (await page.request.get(this.origin + '/ui/nav/agents')).text();
          const states = mirroredEntries(html)
            .filter((e) => entryMatches(e.markup, needle))
            .map((e) => e.state);
          last = states.length ? `entries holding it: ${states.join(', ')}` : 'no mirrored entry holds it';
          return states.includes('online');
        },
        {
          message: `an ONLINE mirrored entry holds ${JSON.stringify(needle)}`,
          timeout: 20_000,
        },
      )
      .toBe(true)
      .catch((e) => {
        throw new Error(`${e.message}\nlast poll: ${last}\nmuster-mirror log:\n${this.log}`);
      });
  }

  viewPath(session: string): string {
    return `/mirror/view?host=${encodeURIComponent(this.host)}&session=${encodeURIComponent(session)}`;
  }

  terminalPath(session: string): string {
    return `/mirror/terminal?host=${encodeURIComponent(this.host)}&session=${encodeURIComponent(session)}`;
  }
}

// mirroredEntries is every mirrored entry of the sidebar's list markup (GET
// /ui/nav/agents: a row, an <a data-nav-agent="mirror">, whole to its </a>),
// with its state: "offline" when the row carries the offline mark
// (data-nav-offline), else "online". The server writes attribute values
// escaped, so a '>' inside a tag is never one, and a row holds no nested <a>.
export function mirroredEntries(html: string): { state: string; markup: string }[] {
  const out: { state: string; markup: string }[] = [];
  const open = /<a\b[^>]*\bdata-nav-agent="mirror"[^>]*>/g;
  for (let m = open.exec(html); m; m = open.exec(html)) {
    const end = html.indexOf('</a>', m.index);
    const markup = html.slice(m.index, end < 0 ? html.length : end + 4);
    out.push({ state: markup.includes('data-nav-offline') ? 'offline' : 'online', markup });
  }
  return out;
}

// entryMatches is whether a row's markup matches waitListed's needle (see
// there): 'data-mirror-claude' is a row that opens a rendered view,
// 'data-f-session="<name>"' a row whose address names that tmux session,
// anything else a substring.
export function entryMatches(markup: string, needle: string): boolean {
  if (needle === 'data-mirror-claude') return /\bhref="\/mirror\/view\?/.test(markup);
  const sess = /^data-f-session="(.*)"$/.exec(needle);
  if (sess) {
    const href = /\bhref="([^"]*)"/.exec(markup)?.[1] ?? '';
    return new URLSearchParams(href.replace(/^[^?]*\?/, '').replace(/&amp;/g, '&')).get('session') === sess[1];
  }
  return markup.includes(needle);
}

// mkchat runs e2e/mkchat: an agent of the caller's own with a persisted chat
// (or, with del, removes it). Every value is invented fixture data.
export function mkchat(name: string, messages: object[] | null, extraEnv: Record<string, string> = {}): void {
  execFileSync('go', ['run', './e2e/mkchat'], {
    cwd: repoRoot,
    env: { ...process.env, DATABASE_URL: dsn, MUSTER_E2E_AGENT: name, ...(messages === null ? { MUSTER_E2E_DELETE: '1' } : {}), ...extraEnv },
    input: messages === null ? '' : JSON.stringify(messages),
  });
}

// chatModel is chat session sid's STORED model, read by e2e/mkchat
// (MUSTER_E2E_SESSION_MODEL) from agent's sessions: "" for one on the agent's
// own model. The chief's sessions list draws no model, so a spec asks the store.
export function chatModel(agent: string, sid: string): string {
  return execFileSync('go', ['run', './e2e/mkchat'], {
    cwd: repoRoot,
    env: { ...process.env, DATABASE_URL: dsn, MUSTER_E2E_AGENT: agent, MUSTER_E2E_SESSION_MODEL: sid },
    input: '',
  }).toString().trim();
}

// chatUsage records one chief turn's usage for chat session sid of agent
// (e2e/mkchat MUSTER_E2E_USAGE): tokens of context, on model — what the chief
// chat's context chip reads, with no runtime answering a turn.
export function chatUsage(agent: string, sid: string, tokens: number, model: string): void {
  execFileSync('go', ['run', './e2e/mkchat'], {
    cwd: repoRoot,
    env: { ...process.env, DATABASE_URL: dsn, MUSTER_E2E_AGENT: agent, MUSTER_E2E_USAGE: `${sid}:${tokens}:${model}` },
    input: '',
  });
}

// clearChatUsage deletes every usage row of chat session sid of agent
// (e2e/mkchat MUSTER_E2E_USAGE_CLEAR): the chat as before any turn reported.
export function clearChatUsage(agent: string, sid: string): void {
  execFileSync('go', ['run', './e2e/mkchat'], {
    cwd: repoRoot,
    env: { ...process.env, DATABASE_URL: dsn, MUSTER_E2E_AGENT: agent, MUSTER_E2E_USAGE_CLEAR: sid },
    input: '',
  });
}
