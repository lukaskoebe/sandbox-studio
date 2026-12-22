//go:build linux

package guest

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// findTextArgs turns the host's [BrowserFind, query] into the agent-browser command that runs
// findTextScript with the query, which goes into it as a JSON literal written here.
func findTextArgs(req agentproto.BrowserCommand) ([]string, error) {
	bad := fmt.Errorf("%s takes a query of up to %d characters", agentproto.BrowserFind, agentproto.MaxBrowserFind)
	if len(req.Args) != 2 || req.Stdin != "" || req.Fresh || req.Screenshot {
		return nil, bad
	}
	var q agentproto.BrowserFindQuery
	if err := json.Unmarshal([]byte(req.Args[1]), &q); err != nil || utf8.RuneCountInString(q.Text) > agentproto.MaxBrowserFind {
		return nil, bad
	}
	query, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	return evalArgs(strings.Replace(findTextScript, "__QUERY__", string(query), 1)), nil
}

// findTextScript finds a text in what the page shows, marks the matches with the browser's own
// highlights, which leave the page's elements alone, and scrolls to one. It answers with how many
// there are, 1,000 at most, and which it went to. A match may run over inline elements but not
// from one block into the next. It reads nothing a form field holds, and looks into open shadow
// roots but not into frames. It stops looking after 1.5 s.
const findTextScript = `(() => {
  const query = __QUERY__;
  const all = "studio-find", one = "studio-find-current", most = 1000;
  const began = performance.now();
  if (typeof Highlight === "undefined") return { count: 0, current: -1 };
  CSS.highlights.delete(all);
  CSS.highlights.delete(one);
  const flat = (s) => {
    s = s.replace(/\s/g, " ");
    if (query.matchCase) return s;
    const small = s.toLowerCase();
    return small.length === s.length ? small : Array.from(s, (c) => (c.toLowerCase().length === c.length ? c.toLowerCase() : c)).join("");
  };
  const wanted = flat(query.text);
  if (!wanted) return { count: 0, current: -1 };
  const skip = new Set(["script", "style", "noscript", "template", "textarea", "select", "option", "input", "svg", "canvas", "iframe", "object", "video", "audio"]);
  const roots = [document], ranges = [];
  let nodes = [], block = null;
  const flush = () => {
    if (!nodes.length) return;
    const text = flat(nodes.map((n) => n.data).join(""));
    for (let at = text.indexOf(wanted); at >= 0 && ranges.length < most; at = text.indexOf(wanted, at + wanted.length)) {
      const range = document.createRange();
      let from = 0, open = false;
      for (const n of nodes) {
        const to = from + n.length;
        if (!open && at < to) { range.setStart(n, at - from); open = true; }
        if (open && at + wanted.length <= to) { range.setEnd(n, at + wanted.length - from); break; }
        from = to;
      }
      const el = range.startContainer.parentElement;
      if (el && el.checkVisibility({ visibilityProperty: true, opacityProperty: true })) ranges.push(range);
    }
    nodes = [];
  };
  const inline = new Map();
  const isInline = (el) => {
    let is = inline.get(el);
    if (is === undefined) inline.set(el, (is = getComputedStyle(el).display.startsWith("inline")));
    return is;
  };
  const blockOf = (n) => {
    let el = n.parentElement;
    while (el && isInline(el)) el = el.parentElement;
    return el;
  };
  const walk = (root) => {
    const it = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT, (n) =>
      n.nodeType === Node.ELEMENT_NODE && skip.has(n.localName) ? NodeFilter.FILTER_REJECT : NodeFilter.FILTER_ACCEPT);
    for (let n = it.nextNode(); n && ranges.length < most && performance.now() - began < 1500; n = it.nextNode()) {
      if (n.nodeType === Node.ELEMENT_NODE) {
        if (n.localName === "br") flush();
        if (n.shadowRoot) { flush(); roots.push(n.shadowRoot); walk(n.shadowRoot); block = null; }
        continue;
      }
      const own = blockOf(n);
      if (own !== block) flush();
      block = own;
      nodes.push(n);
    }
    flush();
  };
  walk(document.body || document.documentElement);
  if (!ranges.length) return { count: 0, current: -1 };
  let current = query.go;
  if (current < 0) {
    current = ranges.findIndex((r) => r.getBoundingClientRect().bottom > 0);
    if (current < 0) current = ranges.length - 1;
  } else current %= ranges.length;
  for (const root of roots) {
    if (root.studioFind) continue;
    const sheet = new CSSStyleSheet();
    sheet.replaceSync("::highlight(" + all + "){background-color:#ffe066;color:#111}::highlight(" + one + "){background-color:#ff9632;color:#111}");
    root.adoptedStyleSheets = [...root.adoptedStyleSheets, sheet];
    Object.defineProperty(root, "studioFind", { value: true });
  }
  const here = new Highlight(ranges[current]);
  here.priority = 1;
  CSS.highlights.set(all, new Highlight(...ranges));
  CSS.highlights.set(one, here);
  const outOf = (r, top, bottom, left, right) => r.top < top || r.bottom > bottom || r.left < left || r.right > right;
  for (let el = ranges[current].startContainer.parentElement; el; el = el.parentElement || (el.getRootNode() instanceof ShadowRoot ? el.getRootNode().host : null)) {
    if (el === document.documentElement || el === document.body) continue;
    if (el.scrollHeight <= el.clientHeight + 1 && el.scrollWidth <= el.clientWidth + 1) continue;
    const css = getComputedStyle(el), box = el.getBoundingClientRect(), at = ranges[current].getBoundingClientRect();
    if (!outOf(at, box.top, box.bottom, box.left, box.right)) continue;
    if (/auto|scroll/.test(css.overflowY)) el.scrollTop += at.top - box.top - box.height / 3;
    if (/auto|scroll/.test(css.overflowX) && (at.left < box.left || at.right > box.right)) el.scrollLeft += at.left - box.left - box.width / 3;
  }
  const at = ranges[current].getBoundingClientRect();
  if (outOf(at, 60, innerHeight - 20, 0, innerWidth))
    scrollBy({ top: at.top < 60 || at.bottom > innerHeight - 20 ? at.top - innerHeight / 3 : 0, left: at.left < 0 || at.right > innerWidth ? at.left - innerWidth / 3 : 0, behavior: "instant" });
  return { count: ranges.length, current };
})()`
