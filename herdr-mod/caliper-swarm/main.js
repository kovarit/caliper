import { View, div } from "gpui-kit";
import { v_flex, h_flex } from "gpui-base";
import { agents, spaces, terminals, props, exec, readTextFile, watchFolder, checking, run, theme, settings, window as appWindow, nextCommand } from "herdr";
import { renderBoard } from "./board.js";
import { renderMembers } from "./members.js";
import { renderGraph } from "./graph.js";

const joinPath = (dir, name) => dir.endsWith("/") || dir.endsWith("\\") ? `${dir}${name}` : `${dir}${dir.includes("\\") ? "\\" : "/"}${name}`;
const formatDuration = ms => {
  const s = Math.max(0, Math.floor((ms || 0) / 1000));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  return h < 24 ? `${h}h` : `${Math.floor(h / 24)}d`;
};
const formatAgo = ts => { const ms = Date.parse(ts || ""); return Number.isFinite(ms) ? `${formatDuration(Date.now() - ms)} ago` : ""; };

function parseStatusPayload(text) {
  let data = null;
  try { data = JSON.parse(text); } catch { return { swarms: [], swarmDir: null, snapshot: null }; }
  if (!data || typeof data !== "object") return { swarms: [], swarmDir: null, snapshot: null };
  const swarms = Array.isArray(data.swarms) ? data.swarms.filter(s => s && (s.dir || s.swarm_dir)) : [];
  const snapshot = data.snapshot || (data.meta && Array.isArray(data.members) ? data : null);
  const swarmDir = data.swarm_dir || data.dir || swarms.find(s => s.status === "active")?.dir || swarms[0]?.dir || null;
  return { swarms, swarmDir, snapshot };
}

function buildViewState(snapshot, swarmDir, liveAt) {
  const base = snapshot && typeof snapshot === "object" ? snapshot : {
    meta: { title: "Caliper Swarm", status: "idle" }, members: [], recent_posts: [], mention_edges: [],
    delivery_queue: [], evidence_summary: { verified_posts: 0, unverified_done: 0 }, event_count: 0, post_count: 0,
  };
  const agentMap = new Map(agents().map(a => [a.address, a]));
  const termMap = new Map(terminals().map(t => [t.address, t]));
  const members = (Array.isArray(base.members) ? base.members : []).map(m => {
    const a = m.terminal ? agentMap.get(m.terminal) : null;
    const term = m.terminal ? termMap.get(m.terminal) : null;
    const liveStatus = a?.status || term?.status || null;
    return { ...m, since: a?.since ?? m.since ?? null, focused: Boolean(a?.focused), has_pane: Boolean(a?.pane), live_status: liveStatus, live_blocked: liveStatus === "blocked" || m.state === "blocked" };
  });
  return { ...base, members, swarm_dir: swarmDir, live_at: liveAt };
}

export default class CaliperSwarm extends View {
  init(_props, cx) {
    this.tab = "board"; this.graphMode = "hive"; this.graphWidth = 440;
    this.filter = null; this.follow = true; this.swarms = [];
    this.swarmDir = props()?.swarmDir || null; this.snapshot = null;
    this.error = null; this.loading = false; this.closed = false;
    this.watch = null; this.watchDir = null; this.liveAt = null; this.spaceKey = null;
    this.handle = cx.focus_handle();
    if (checking()) return;
    this.refresh(cx);
    this.timerTask = cx.timer.every(3000, cx => {
      if (!this.closed && !this.loading && appWindow()?.active !== false) this.refresh(cx);
    });
    cx.spawn(async cx => {
      try {
        while (!this.closed) {
          const cmd = await nextCommand();
          if (this.closed) break;
          if (cmd === "focus") this.handle.focus();
          else if (cmd === "refresh") this.refresh(cx);
          cx.notify();
        }
      } catch {}
    });
  }

  close() {
    this.closed = true;
    this.watch?.cancel(); this.watch = null; this.watchDir = null;
    this.timerTask?.cancel?.(); this.timerTask = null;
  }

  startWatch(dir, on, cx) {
    if (!dir || on || this.watchDir === dir) return;
    this.watch?.cancel();
    this.watchDir = dir;
    cx.spawn(async cx => {
      try {
        while (!this.closed && this.watchDir === dir) {
          const handle = watchFolder(dir);
          this.watch = handle;
          const paths = await handle;
          if (this.closed || this.watch !== handle) break;
          if (paths.length) this.refresh(cx);
        }
      } catch {
        if (this.watchDir === dir) { this.watch = null; this.watchDir = null; }
      }
    });
  }

  refresh(cx) {
    if (this.loading || this.closed || checking()) return;
    const pinnedDir = props()?.swarmDir || null;
    const space = spaces().find(s => s.active) || null;
    const activeFolder = space?.folder || "", on = space?.machine ?? null;
    const nextSpaceKey = pinnedDir ? `pin:${pinnedDir}` : JSON.stringify([on, activeFolder]);
    if (this.spaceKey && this.spaceKey !== nextSpaceKey) {
      this.watch?.cancel(); this.watch = null; this.watchDir = null;
      this.swarmDir = pinnedDir; this.swarms = []; this.snapshot = null; this.filter = null; this.error = null;
    }
    this.spaceKey = nextSpaceKey; this.loading = true;
    cx.spawn(async cx => {
      try {
        let dir = pinnedDir || this.swarmDir, inlineSnap = null;
        if (!pinnedDir && activeFolder) {
          const res = await exec("caliper", ["swarm", "status", "--json", "--cwd", activeFolder], { on, timeout: 8000 });
          if (this.closed || this.spaceKey !== nextSpaceKey) return;
          if (res.code === 0 && res.stdout.trim()) {
            const parsed = parseStatusPayload(res.stdout);
            this.swarms = parsed.swarms; inlineSnap = parsed.snapshot;
            if (!dir || (this.swarms.length && !this.swarms.some(s => (s.dir || s.swarm_dir) === dir))) dir = parsed.swarmDir;
          } else if (!dir && res.stderr?.trim()) this.error = res.stderr.trim();
        }
        if (this.closed || this.spaceKey !== nextSpaceKey) return;
        this.swarmDir = dir || null;
        if (!dir) { this.snapshot = inlineSnap; this.liveAt = inlineSnap ? Date.now() : null; if (inlineSnap) this.error = null; return; }
        this.startWatch(dir, on, cx);
        const text = await readTextFile(joinPath(dir, "snapshot.json"), { on });
        if (this.closed || this.spaceKey !== nextSpaceKey) return;
        if (text) { this.snapshot = JSON.parse(text); this.error = null; this.liveAt = Date.now(); }
        else if (inlineSnap) { this.snapshot = inlineSnap; this.error = null; this.liveAt = Date.now(); }
        else this.error = "snapshot.json not found yet.";
      } catch (err) {
        if (!this.snapshot) this.error = String(err?.message || err || "Unable to load swarm status.");
      } finally {
        this.loading = false;
        if (!this.closed) cx.notify();
      }
    });
  }

  cycleSwarm(cx) {
    if (this.swarms.length < 2) return;
    const dirs = this.swarms.map(s => s.dir || s.swarm_dir).filter(Boolean);
    const next = dirs[(dirs.indexOf(this.swarmDir) + 1) % dirs.length];
    this.swarmDir = next;
    this.watch?.cancel();
    this.watch = null;
    this.watchDir = null;
    this.filter = null;
    this.refresh(cx);
  }

  jump(terminal) {
    if (!terminal) return;
    try {
      const hasPane = agents().some(a => a.address === terminal && a.pane);
      run(hasPane ? "agent.focus" : "terminal.peek", { terminal });
    } catch {}
  }

  render() {
    const t = theme();
    const viewState = this.snapshot ? buildViewState(this.snapshot, this.swarmDir, this.liveAt) : null;
    const isLive = Boolean(viewState && viewState.meta?.status !== "closed");
    const badge = (text, fg, bg) => div().flex_none().px(5).py(1).rounded(4).text_size(10).font_medium().bg(bg).text_color(fg).child(text);
    const chip = (id, label, active, onClick) => h_flex().id(id).h(22).px(8).flex_none().items_center().rounded(11)
      .border_1().border_color(active ? t.accent : t.border).bg(active ? t.selected : t.surface)
      .text_size(10.5).font_medium().text_color(active ? t.foreground : t.muted)
      .cursor_pointer().hover(s => s.bg(t.hover)).on_click(onClick).child(label);
    const alpha = (c, a) => (typeof c === "string" && c.startsWith("#") && c.length >= 7) ? c.slice(0, 7) + a : c;
    const zoom = () => { const z = Number(settings()?.zoom); return Number.isFinite(z) && z > 0 ? z : 1; };
    const ui = { t, badge, chip, alpha, zoom, formatAgo, formatDuration };
    const ctx = {
      filter: this.filter, setFilter: (v, cx) => { this.filter = v; cx.notify(); },
      follow: this.follow, setFollow: (v, cx) => { this.follow = v; cx.notify(); },
      graphMode: this.graphMode, setGraphMode: (v, cx) => { this.graphMode = v; cx.notify(); },
      graphWidth: this.graphWidth, setGraphWidth: (v, cx) => { this.graphWidth = v; cx.notify(); },
      openBoardFor: (name, cx) => { this.filter = name; this.tab = "board"; cx.notify(); },
      jump: term => this.jump(term),
    };
    const postCount = viewState?.post_count ?? viewState?.recent_posts?.length ?? 0;
    const memberCount = viewState?.members?.filter(m => m.state !== "killed").length ?? 0;
    const tabBtn = (id, label) => chip(`tab-${id}`, label, this.tab === id, (_e, cx) => { this.tab = id; cx.notify(); });

    return v_flex().id("caliper-swarm").size_full().min_h(0).overflow_hidden().bg(t.background).text_color(t.foreground)
      .track_focus(this.handle)
      .on_key_down((e, cx) => {
        if (e.key === "1") { this.tab = "board"; cx.notify(); }
        else if (e.key === "2") { this.tab = "members"; cx.notify(); }
        else if (e.key === "3") { this.tab = "graph"; cx.notify(); }
        else if (e.key === "r") this.refresh(cx);
      })
      .child(v_flex().flex_none().px(12).py(8).gap(6).border_b(1).border_color(t.border).bg(t.chrome)
        .child(h_flex().w_full().gap(8).items_center()
          .child(div().flex_1().min_w(0).truncate().text_size(13).font_semibold().child(viewState?.meta?.title || "Caliper Swarm"))
          .child(h_flex().gap(4).items_center().flex_none()
            .child(div().w(7).h(7).rounded_full().bg(isLive ? t.ansi2 : t.dim)
              .when(isLive, el => el.loop("opacity", { from: 0.45, to: 1, period: 1400 })))
            .child(div().text_size(10.5).text_color(isLive ? t.ansi2 : t.dim).child(isLive ? "Live" : "Idle")))
          .when(this.swarms.length > 1, el => el.child(chip("swarm-switch", `${this.swarms.length} swarms`, false, (_e, cx) => this.cycleSwarm(cx))))
          .child(chip("swarm-refresh", "Refresh", false, (_e, cx) => this.refresh(cx))))
        .child(h_flex().gap(5).items_center()
          .child(tabBtn("board", `Board ${postCount}`))
          .child(tabBtn("members", `Members ${memberCount}`))
          .child(tabBtn("graph", "Graph"))))
      .child(v_flex().flex_1().min_h(0).p(10).overflow_hidden()
        .when(!viewState, el => el.child(v_flex().p(16).gap(6).rounded(10).border_1().border_color(t.border).bg(t.surface)
          .child(div().text_size(13).font_semibold().text_color(t.foreground).child("No active Caliper swarm"))
          .child(div().text_size(11.5).text_color(t.muted).child("Start one with: caliper start"))
          .when(Boolean(this.error), e => e.child(div().text_size(11).text_color(t.dim).child(this.error)))))
        .when(Boolean(viewState && this.tab === "board"), el => el.child(renderBoard(viewState, ui, ctx)))
        .when(Boolean(viewState && this.tab === "members"), el => el.child(renderMembers(viewState, ui, ctx)))
        .when(Boolean(viewState && this.tab === "graph"), el => el.child(renderGraph(viewState, ui, ctx))));
  }
}
