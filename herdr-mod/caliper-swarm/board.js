import { div, uniform_list } from "gpui-kit";
import { v_flex, h_flex, TextView, Scrollbar } from "gpui-base";

const KIND_COLOR = (kind, t) =>
  kind === "done" || kind === "verdict" ? t.ansi2
    : kind === "blocker" ? t.ansi1
      : kind === "question" ? t.blocked
        : kind === "brief" ? t.accent
          : kind === "system" ? t.dim
            : t.ansi4;

function evidenceInfo(post) {
  const list = Array.isArray(post.evidence) ? post.evidence : [];
  if (!list.length) return null;
  const first = list[0];
  const code = first?.exit_code;
  const complete = Boolean(
    first?.cmd?.trim() && first?.target?.trim() && first?.ts?.trim() && typeof code === "number"
  );
  if (complete && code === 0) return { state: "pass", text: `${first.cmd} · exit 0` };
  if (typeof code === "number" && code !== 0) return { state: "fail", text: `${first.cmd || "cmd"} · exit ${code}` };
  return { state: "unverified", text: first?.cmd ? `${first.cmd} · UNVERIFIED` : "UNVERIFIED" };
}

function compactMarkdown(body) {
  const text = String(body ?? "").replace(/\r\n/g, "\n").trim();
  if (!text) return "_(empty)_";
  const lines = text.split("\n").slice(0, 3).join("\n");
  return lines.length > 260 ? `${lines.slice(0, 257)}...` : lines;
}

function postRow(post, memberMap, ui) {
  const { t, badge, formatAgo } = ui;
  const ev = evidenceInfo(post);
  const needsEvidence = post.kind === "done" || post.kind === "verdict";
  const sender = memberMap.get(post.from);
  const mentions = Array.isArray(post.mentions) ? post.mentions.slice(0, 4) : [];
  const kColor = KIND_COLOR(post.kind, t);
  const evColor = ev?.state === "pass" ? t.ansi2 : ev?.state === "fail" ? t.ansi1 : t.blocked;

  return v_flex().w_full().h(108).px(10).py(7).gap(4).overflow_hidden()
    .rounded(8).border_1().border_color(t.border).bg(t.surface)
    .child(h_flex().w_full().gap(6).items_center().flex_none()
      .child(badge(`#${post.seq}`, t.muted, t.raised))
      .child(div().text_size(12).font_semibold().text_color(sender?.terminal ? t.accent : t.foreground).child(post.from || "unknown"))
      .child(badge(post.kind || "update", kColor, ui.alpha(kColor, "1a")))
      .when(mentions.length > 0, el => el.child(div().flex_1().min_w(0).truncate().text_size(10.5).text_color(t.dim)
        .child(mentions.map(m => `@${m}`).join(" "))))
      .when(mentions.length === 0, el => el.child(div().flex_1()))
      .child(div().flex_none().text_size(10.5).text_color(t.dim).child(formatAgo(post.ts))))
    .child(div().flex_1().min_h(0).overflow_hidden().text_size(11.5).text_color(t.foreground)
      .child(TextView.markdown(`caliper-post-md-${post.seq}`, compactMarkdown(post.body)).raw_html(false).scrollable(false)))
    .child(h_flex().w_full().h(18).gap(6).items_center().flex_none()
      .when(Boolean(ev), el => el.child(div().min_w(0).truncate().px(5).py(1).rounded(4).text_size(10)
        .bg(ui.alpha(evColor, "1a")).text_color(evColor).child(ev.text)))
      .when(!ev && needsEvidence, el => el.child(badge("UNVERIFIED", t.blocked, ui.alpha(t.blocked, "1a"))))
      .child(div().flex_1())
      .when(sender?.terminal, el => el.child(div().flex_none().text_size(10).text_color(t.dim).child("click -> jump"))));
}

/**
 * Pure Board renderer accepting a plain snapshot-shaped `viewState`.
 * Ready for v3.1 timeline replay without signature changes.
 */
export function renderBoard(viewState, ui, ctx) {
  const { t, chip } = ui;
  const members = Array.isArray(viewState?.members) ? viewState.members : [];
  const posts = Array.isArray(viewState?.recent_posts) ? viewState.recent_posts : [];
  const memberMap = new Map(members.map(m => [m.name, m]));
  const names = [...new Set([...members.map(m => m.name), ...posts.map(p => p.from)].filter(Boolean))];
  const filtered = ctx.filter ? posts.filter(p => p.from === ctx.filter || (p.mentions ?? []).includes(ctx.filter)) : posts;
  const ordered = ctx.follow ? [...filtered].reverse() : filtered;
  const bySeq = new Map(ordered.map(p => [String(p.seq), p]));

  return v_flex().size_full().min_h(0).gap(8)
    .child(h_flex().w_full().flex_none().gap(5).items_center().flex_wrap()
      .child(chip("board-filter-all", "All", !ctx.filter, (_e, cx) => ctx.setFilter(null, cx)))
      .children(names.slice(0, 10).map(name =>
        chip(`board-filter-${name}`, name, ctx.filter === name, (_e, cx) => ctx.setFilter(ctx.filter === name ? null : name, cx))))
      .child(div().flex_1())
      .child(chip("board-follow", ctx.follow ? "Follow: latest" : "Follow: oldest", ctx.follow, (_e, cx) => ctx.setFollow(!ctx.follow, cx))))
    .child(div().flex_1().min_h(0).relative()
      .when(ordered.length === 0, el => el.child(div().p(16).text_size(12).text_color(t.dim)
        .child(ctx.filter ? `No posts matching "${ctx.filter}".` : "No swarm posts yet.")))
      .when(ordered.length > 0, el => el
        .child(uniform_list("caliper-board-list", ordered.length, i => String(ordered[i].seq), range =>
          ordered.slice(range.start, range.end).map(p => div().w_full().pb(6).child(postRow(p, memberMap, ui))))
          .size_full()
          .on_item_click((key, cx) => {
            const post = bySeq.get(key);
            const term = post ? memberMap.get(post.from)?.terminal : null;
            if (term) ctx.jump(term, cx);
          }))
        .child(Scrollbar.vertical("caliper-board-list").absolute().inset_0())));
}
