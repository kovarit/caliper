import { div, svg, PathBuilder } from "gpui-kit";
import { v_flex, h_flex } from "gpui-base";

const HIVE_H = 310, MENTION_H = 320;
const COORD_ICON = "mods/caliper-swarm/assets/coordinator.svg";
const WORKER_ICON = "mods/caliper-swarm/assets/worker.svg";
const hexPoints = (cx, cy, r) => Array.from({ length: 6 }, (_, i) => {
  const a = (Math.PI / 3) * i - Math.PI / 2;
  return [cx + r * Math.cos(a), cy + r * Math.sin(a)];
});

function paintHex(cx, cy, r, fill, stroke, strokeW, W, H) {
  const pts = hexPoints(cx, cy, r);
  const fPath = PathBuilder.fill().add_polygon(pts, true).build();
  const sPath = PathBuilder.stroke(strokeW).add_polygon(pts, true).build();
  return div().absolute().top(0).left(0).w(W).h(H)
    .child(globalThis.window.paint_path(fPath, fill).absolute().top(0).left(0).w(W).h(H))
    .child(globalThis.window.paint_path(sPath, stroke).absolute().top(0).left(0).w(W).h(H));
}

function paintEdge(x1, y1, x2, y2, color, width, dash, W, H) {
  const mx = (x1 + x2) / 2, my = (y1 + y2) / 2;
  const builder = PathBuilder.stroke(width);
  if (dash) builder.dash_array(dash);
  const path = builder.move_to(x1, y1).curve_to(x2, y2, mx, my).build();
  return globalThis.window.paint_path(path, color).absolute().top(0).left(0).w(W).h(H);
}

function legendItem(label, color, dashed) {
  const path = (dashed ? PathBuilder.stroke(2).dash_array([4, 3]) : PathBuilder.stroke(2.5))
    .move_to(0, 5).line_to(22, 5).build();
  return h_flex().gap(5).items_center()
    .child(div().w(22).h(10).relative().child(globalThis.window.paint_path(path, color).size_full()))
    .child(div().text_size(10.5).text_color(color).child(label));
}

function memberStatusColor(m, t) {
  if (m.state === "killed") return t.dim;
  if (m.live_blocked || m.state === "blocked") return t.blocked;
  if (m.live_status === "working" || m.state === "working" || m.state === "starting") return t.working;
  return t.idle;
}

function hasVerifiedDone(member, posts) {
  return posts.some(p => p.from === member.name && p.kind === "done" &&
    Array.isArray(p.evidence) && p.evidence.some(e =>
      e?.cmd?.trim() && e?.target?.trim() && e?.ts?.trim() && e?.exit_code === 0));
}

function renderHive(viewState, W, ui, ctx) {
  const { t } = ui;
  const members = Array.isArray(viewState?.members) ? viewState.members : [];
  const posts = Array.isArray(viewState?.recent_posts) ? viewState.recent_posts : [];
  const queue = Array.isArray(viewState?.delivery_queue) ? viewState.delivery_queue : [];
  const coordName = viewState?.meta?.coordinator_member || "coordinator";
  const coord = members.find(m => m.name === coordName || m.role === "lead") || null;
  const workers = members.filter(m => m !== coord && m.state !== "killed");

  const isBlocked = m => m.live_blocked || m.state === "blocked";
  const isWorking = m => !isBlocked(m) && (m.live_status === "working" || m.state === "working" || m.state === "starting");
  const working = workers.filter(isWorking);
  const blocked = workers.filter(isBlocked);
  const done = workers.filter(m => !isBlocked(m) && !isWorking(m) && hasVerifiedDone(m, posts));
  const pendingCount = queue.filter(q => q.status === "pending" || q.status === "deferred").length;

  const coordX = W / 2, coordY = 228, coordR = 56;
  const clusterY = 82, clusterR = 46;
  const clusters = [
    { id: "working", label: "Working", list: working, x: W * 0.2, color: t.working, edge: t.ansi4, dash: null },
    { id: "blocked", label: "Blocked", list: blocked, x: W * 0.5, color: t.blocked, edge: t.blocked, dash: [6, 4] },
    { id: "done", label: "Done", list: done, x: W * 0.8, color: t.ansi2, edge: t.ansi2, dash: null },
  ];

  const layer = div().w(W).h(HIVE_H).relative().overflow_hidden().rounded(10).border_1().border_color(t.border).bg(t.canvas);
  for (const c of clusters) {
    const active = c.list.length > 0 || (c.id === "blocked" && pendingCount > 0);
    layer.child(paintEdge(c.x, clusterY + clusterR - 4, coordX, coordY - coordR + 4, active ? c.edge : t.border, active ? 2.4 : 1.2, c.dash, W, HIVE_H));
    layer.child(paintHex(c.x, clusterY, clusterR, ui.alpha(c.color, active ? "22" : "0d"), active ? c.color : t.border, active ? 2 : 1.2, W, HIVE_H));
    const shown = c.list.slice(0, 3), overflow = Math.max(0, c.list.length - 3);
    layer.child(v_flex().id(`hive-${c.id}`).absolute().left(c.x - 40).top(clusterY - 30).w(80).h(60)
      .items_center().justify_center().gap(2)
      .when(Boolean(c.list[0]?.terminal), el => el.cursor_pointer().on_click((_e, cx) => ctx.jump(c.list[0].terminal, cx)))
      .child(div().text_size(18).font_bold().text_color(active ? c.color : t.dim).child(String(c.list.length)))
      .child(div().text_size(10).font_medium().text_color(t.muted).child(c.label))
      .child(h_flex().gap(2).items_center()
        .children(shown.map(() => svg(WORKER_ICON).size(11).text_color(c.color)))
        .when(overflow > 0, el => el.child(div().text_size(9).font_semibold().text_color(c.color).child(`+${overflow}`)))));
  }

  const total = workers.length || members.length;
  layer.child(paintHex(coordX, coordY, coordR, t.surface, t.accent, 2.2, W, HIVE_H));
  layer.child(v_flex().id("hive-coordinator").absolute().left(coordX - 48).top(coordY - 40).w(96).h(80)
    .items_center().justify_center().gap(2)
    .when(Boolean(coord?.terminal), el => el.cursor_pointer().on_click((_e, cx) => ctx.jump(coord.terminal, cx)))
    .child(svg(COORD_ICON).size(22).text_color(t.accent))
    .child(div().text_size(11.5).font_semibold().text_color(t.foreground).truncate().child(coord?.name || coordName))
    .child(div().text_size(10).text_color(done.length > 0 ? t.ansi2 : t.muted).child(`${done.length} of ${total} done`)));

  return v_flex().gap(8).items_center()
    .child(layer)
    .child(h_flex().gap(14).items_center().flex_wrap().justify_center()
      .child(legendItem("Tasks done", t.ansi2, false))
      .child(legendItem("Message just sent", t.ansi4, false))
      .child(legendItem("Waiting on", t.blocked, true)));
}

function renderMentions(viewState, W, ui, ctx) {
  const { t } = ui;
  const members = (Array.isArray(viewState?.members) ? viewState.members : []).filter(m => m.state !== "killed");
  const edges = Array.isArray(viewState?.mention_edges) ? viewState.mention_edges : [];
  const queue = Array.isArray(viewState?.delivery_queue) ? viewState.delivery_queue : [];
  if (!members.length) {
    return div().p(16).text_size(12).text_color(t.dim).child("No active members for mention graph.");
  }

  const cx0 = W / 2, cy0 = MENTION_H / 2, rx = Math.max(85, W * 0.34), ry = 108;
  const pos = new Map();
  members.forEach((m, i) => {
    const a = (Math.PI * 2 * i) / members.length - Math.PI / 2;
    pos.set(m.name, { x: cx0 + rx * Math.cos(a), y: cy0 + ry * Math.sin(a), m });
  });

  const layer = div().w(W).h(MENTION_H).relative().overflow_hidden().rounded(10).border_1().border_color(t.border).bg(t.canvas);
  for (const e of edges) {
    const a = pos.get(e.from), b = pos.get(e.to);
    if (!a || !b || a === b) continue;
    const width = Math.min(4.5, 1.2 + (e.count || 1) * 0.7);
    const dx = (b.x - a.x) * 0.14, dy = (b.y - a.y) * 0.14;
    const ctrlX = (a.x + b.x) / 2 - dy, ctrlY = (a.y + b.y) / 2 + dx;
    const path = PathBuilder.stroke(width).move_to(a.x, a.y).curve_to(b.x, b.y, ctrlX, ctrlY).build();
    layer.child(globalThis.window.paint_path(path, t.ansi4).absolute().top(0).left(0).w(W).h(MENTION_H));
  }
  for (const q of queue) {
    if (q.status === "delivered") continue;
    const a = pos.get(q.from), b = pos.get(q.target);
    if (!a || !b || a === b) continue;
    const path = PathBuilder.stroke(1.8).dash_array([5, 4]).move_to(a.x, a.y)
      .curve_to(b.x, b.y, (a.x + b.x) / 2, (a.y + b.y) / 2 - 20).build();
    const color = q.status === "failed" ? t.ansi1 : t.blocked;
    layer.child(globalThis.window.paint_path(path, color).absolute().top(0).left(0).w(W).h(MENTION_H));
  }
  for (const [name, p] of pos) {
    const sc = memberStatusColor(p.m, t);
    layer.child(h_flex().id(`mnode-${name}`).absolute().left(Math.max(4, Math.min(W - 104, p.x - 50))).top(Math.max(4, Math.min(MENTION_H - 36, p.y - 16)))
      .w(100).h(32).px(7).gap(5).items_center().rounded(8).border_1().border_color(sc).bg(t.surface).cursor_pointer()
      .hover(s => s.bg(t.hover)).tooltip("Click: filter Board · Right-click: jump")
      .on_click((_e, cx) => ctx.openBoardFor(name, cx))
      .on_mouse_down("right", (_e, cx) => { if (p.m.terminal) ctx.jump(p.m.terminal, cx); })
      .child(svg(p.m.role === "lead" ? COORD_ICON : WORKER_ICON).size(13).flex_none().text_color(sc))
      .child(div().flex_1().min_w(0).truncate().text_size(11).font_medium().text_color(t.foreground).child(name)));
  }

  return v_flex().gap(6).items_center()
    .child(layer)
    .child(div().text_size(10.5).text_color(t.dim).child("Solid blue: @mention count · Dashed amber: pending delivery · Click node to filter Board"));
}

/**
 * Pure Graph renderer (`Hive` + `Mentions`) accepting a snapshot-shaped `viewState`.
 * Ready for v3.1 timeline replay without signature changes.
 */
export function renderGraph(viewState, ui, ctx) {
  const { chip, zoom } = ui;
  const W = Math.max(300, Math.min(680, Math.round(ctx.graphWidth || 440)));
  return v_flex().id("caliper-graph-root").size_full().min_h(0).gap(8)
    .on_size_change((size, cx) => {
      const logicalW = size?.width > 0 ? size.width / zoom() : 0;
      if (logicalW > 0 && Math.abs(logicalW - (ctx.graphWidth || 0)) > 8) ctx.setGraphWidth(logicalW, cx);
    })
    .child(h_flex().gap(6).items_center().flex_none()
      .child(chip("graph-mode-hive", "Hive", ctx.graphMode === "hive", (_e, cx) => ctx.setGraphMode("hive", cx)))
      .child(chip("graph-mode-mentions", "Mentions", ctx.graphMode === "mentions", (_e, cx) => ctx.setGraphMode("mentions", cx))))
    .child(div().flex_1().min_h(0).overflow_y_scroll()
      .child(ctx.graphMode === "mentions" ? renderMentions(viewState, W, ui, ctx) : renderHive(viewState, W, ui, ctx)));
}
