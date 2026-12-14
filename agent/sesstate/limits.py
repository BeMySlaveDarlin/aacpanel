"""List limits and the two operations over them: cut the text, forget the old."""

MAX_ITEMS = 40
MAX_TEXT = 200
MAX_WORK_NAMES = 8
MAX_WORK_LABEL = 80


def _short(text):
    text = " ".join(str(text or "").split())
    return text[:MAX_TEXT]


def work_label(text):
    """Returns one collapsed single-line label for a background work item."""
    line = " ".join(str(text or "").split())
    if len(line) > MAX_WORK_LABEL:
        return line[:MAX_WORK_LABEL - 1] + "…"
    return line


def work_names(tasks=(), agents=(), workflows=(), observers=()):
    """Collects distinct short names of live background work up to MAX_WORK_NAMES."""
    out = []
    seen = set()

    def add(raw):
        label = work_label(raw)
        if not label or label in seen:
            return
        seen.add(label)
        out.append(label)

    for task in tasks or ():
        if isinstance(task, dict):
            add(task.get("text") or task.get("line") or task.get("id"))
        if len(out) >= MAX_WORK_NAMES:
            return out
    for agent in agents or ():
        if isinstance(agent, dict):
            add(agent.get("name") or agent.get("id"))
        if len(out) >= MAX_WORK_NAMES:
            return out
    for flow in workflows or ():
        if isinstance(flow, dict):
            add(flow.get("name") or flow.get("text") or flow.get("id"))
        if len(out) >= MAX_WORK_NAMES:
            return out
    for obs in observers or ():
        if isinstance(obs, str):
            add(obs)
        if len(out) >= MAX_WORK_NAMES:
            return out
    return out


def _prune(store):
    if len(store) <= MAX_ITEMS:
        return
    old = sorted(store.items(), key=lambda kv: kv[1].get("at") or "")
    for key, _ in old[:len(store) - MAX_ITEMS]:
        store.pop(key, None)
