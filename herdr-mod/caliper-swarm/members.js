import { div, svg } from "gpui-kit";
import { v_flex, h_flex, Scrollbar } from "gpui-base";

const GROUPS = [
  { key: "working", label: "Working", color: t => t.working },
  { key: "blocked", label: "Blocked", color: t => t.blocked },
  { key: "waiting", label: "Waiting", color: t => t.idle },
  { key: "retired", label: "Retired", color: t => t.dim },
];

function groupOf(member) {
  if (member.state === "killed") return "retired";
  if (member.live_blocked || member.state === "blocked") return "blocked";
  if (member.live_status === "working" || member.state === "working" || member.state === "starting") return "working";
  return "waiting";
}

function memberCard(m, color, ui, ctx) {
  const { t, badge, formatDuration } = ui;
  const icon = m.role === "lead"
    ? "mods/caliper-swarm/assets/coordinator.svg"
    : "mods/caliper-swarm/assets/worker.svg";
  const ws = m.workspace_mode === "worktree" ? "wt" : "inherit";
  const src = m.status_source || "snapshot";
  const engineLabel = m.model && m.model !== "default" ? `${m.engine} · ${m.model}` : m.engine || "unknown";
  const canJump = Boolean(m.terminal && m.state !== "killed");

  return h_flex().id(`member-${m.name}`).w_full().px(10).py(8).gap(9).items_center()
    .rounded(8).border_1().border_color(m.focused ? t.accent : t.border).bg(t.surface)
    .when(canJump, el => el.cursor_pointer().hover(s => s.bg(t.hover)).on_click((_e, cx) => ctx.jump(m.terminal, cx)))
    .child(svg(icon).size(18).flex_none().text_color(color))
    .child(v_flex().flex_1().min_w(0).gap(3)
      .child(h_flex().gap(6).items_center()
        .child(div().text_size(12.5).font_semibold().text_color(t.foreground).truncate().child(m.name))
        .when(Boolean(m.role), el => el.child(badge(m.role, t.muted, t.raised)))
        .when(Boolean(m.focused), el => el.child(badge("focused", t.accent, ui.alpha(t.accent, "1a"))))
        .when(typeof m.since === "number", el => el.child(div().text_size(10).text_color(t.dim).child(formatDuration(Date.now() - m.since)))))
      .child(h_flex().gap(5).items_center().flex_wrap()
        .child(badge(engineLabel, t.ansi4, ui.alpha(t.ansi4, "18")))
        .child(badge(ws, ws === "wt" ? t.accent : t.muted, t.raised))
        .child(badge(src, src === "osc7501" ? t.ansi2 : t.blocked, t.raised)))
      .when(Boolean(m.last_error), el => el.child(div().truncate().text_size(10.5).text_color(t.ansi1).child(m.last_error))))
    .child(v_flex().flex_none().items_center().gap(2)
      .child(div().text_size(10.5).text_color(t.muted).child(m.last_post_seq ? `#${m.last_post_seq}` : "—"))
      .child(div().text_size(9.5).text_color(canJump ? t.accent : t.dim).child(canJump ? (m.has_pane ? "focus" : "peek") : "gone")));
}

/**
 * Pure Members renderer grouping participants into Working / Blocked / Waiting / Retired.
 */
export function renderMembers(viewState, ui, ctx) {
  const { t, badge } = ui;
  const members = Array.isArray(viewState?.members) ? viewState.members : [];
  if (!members.length) {
    return div().p(16).text_size(12).text_color(t.dim).child("No registered swarm members yet.");
  }
  const buckets = { working: [], blocked: [], waiting: [], retired: [] };
  for (const m of members) buckets[groupOf(m)].push(m);

  return div().size_full().min_h(0).relative()
    .child(v_flex().id("caliper-members-scroll").size_full().overflow_y_scroll().gap(10).pr(6)
      .children(GROUPS.filter(g => buckets[g.key].length > 0).map(g => {
        const list = buckets[g.key];
        const color = g.color(t);
        return v_flex().gap(5)
          .child(h_flex().gap(6).items_center().px(2)
            .child(div().w(7).h(7).rounded_full().bg(color))
            .child(div().text_size(11).font_semibold().text_color(t.muted).child(g.label))
            .child(badge(String(list.length), color, ui.alpha(color, "1a"))))
          .children(list.map(m => memberCard(m, color, ui, ctx)));
      })))
    .child(Scrollbar.vertical("caliper-members-scroll").absolute().inset_0());
}
