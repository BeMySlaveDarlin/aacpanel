"""Feed cards: artifact, brief, secret asked for, call of the person, files sent to the human, answered question round, answered permissions, alarm firing."""
import re

import sesstate

from .limits import MAX_TEXT, cut


def artifact_card(data, use, at, pos):
    """Returns an artifact card built from call arguments, or None when it is not a publish."""
    fields = sesstate.artifact_fields(data)
    if not fields:
        return None
    card = {"role": "artifact", "use": use or "",
            "title": fields.get("title") or fields["file"],
            "file": fields["file"], "at": at, "pos": pos}
    for field in ("desc", "label", "note", "icon"):
        if fields.get(field):
            card[field] = fields[field]
    return card


def sent_card(result, use, at, pos):
    """Returns a card for the files a call delivered to the human, or None when none went.

    The card is built from the answer, not from the call: the call names what
    it wants sent, and only the answer says what reached the human. A call
    that failed answers with an error and no attachments — it stays a plain
    call in the run, with the error readable in its details, and gives no card.
    """
    result = sesstate.sent_result(result)
    files = [{"path": f["path"], "name": f["file"],
              **{k: f[k] for k in ("size", "media") if k in f}}
             for f in sesstate.sent_files(result)]
    if not files:
        return None
    body, trimmed = cut(str(result.get("caption") or "").strip(), MAX_TEXT)
    card = {"role": "sent", "use": use or "", "files": files, "at": at, "pos": pos}
    if body:
        card["text"] = body
        card["cut"] = trimmed
    return card


# The call that publishes a brief through the panel's server, by the name
# claude gives it.
BRIEF_TOOL = "mcp__aacpanel__brief_publish"

# What a published brief leaves in the run, by the kind of call that published
# it. The tool answers with the name first. A shell call prints a line of its
# own among whatever else its command printed: one command line may check a
# document and publish it too.
BRIEF_BY = {
    "tool": re.compile(r"Published as ([A-Za-z0-9][A-Za-z0-9._-]{0,63})[:.]").match,
    "shell": re.compile(r"^OK published as ([A-Za-z0-9][A-Za-z0-9._-]{0,63}):", re.M).search,
}


def brief_card(text, by, shelf, use, at, pos):
    """Returns a card for a brief the session published, or None when none went.

    The card is built from the answer of the call, not from what the call was
    given: a call that did not reach the collector says why and publishes
    nothing, and a card for it would send the reader to a document that is not
    there. By is the kind of call, a key of BRIEF_BY. What the document is
    about comes from the shelf, which is where the collector just put it;
    without the shelf the card still points at the brief by its name.
    """
    read = BRIEF_BY.get(by)
    found = read(text or "") if read else None
    if not found:
        return None
    brief_id = found.group(1)
    card = {"role": "brief", "use": use or "", "id": brief_id, "at": at, "pos": pos}
    doc = shelf(brief_id) if shelf else None
    if isinstance(doc, dict):
        card["title"] = doc.get("title") or brief_id
        if doc.get("eyebrow"):
            card["eyebrow"] = doc["eyebrow"]
        asking = [q for q in doc.get("questions") or []
                  if isinstance(q, dict) and q.get("kind", "pick") != "none"]
        card["questions"] = len(asking)
    else:
        card["title"] = brief_id
        card["questions"] = 0
    return card


# The call that asks the person for a secret through the panel's server, by
# the name claude gives it. The tool answers with the name first, and only
# when it asked: a refusal says what was wrong and names nothing.
SECRET_TOOL = "mcp__aacpanel__secret_ask"

SECRET_ASKED = re.compile(r"Asked as ([a-z0-9][a-z0-9._-]{0,63})(?: \(act ([a-f0-9]{32})\))?\.").match


def secret_call(data):
    """Returns what the card of a secret takes from its call, kept until the answer comes."""
    data = data if isinstance(data, dict) else {}
    return {"title": str(data.get("title") or ""), "template": str(data.get("template") or "")}


def secret_card(text, call, use, at, pos):
    """Returns a card for a secret the session asked for, or None when it asked nothing.

    The name comes from the answer, the title and the notepad from the call:
    a call the tool refused gives no card. New cards carry the durable act id.
    """
    found = SECRET_ASKED(text or "")
    if not found:
        return None
    return {"role": "secret", "use": use or "", "name": found.group(1),
            **({"id": found.group(2)} if found.group(2) else {}),
            "title": call.get("title", ""), "template": call.get("template", ""),
            "at": at, "pos": pos}


REQUEST_TOOL = "mcp__aacpanel__request"
REQUEST_ASKED = re.compile(r"Requested as ([a-f0-9]{32})\.").match


def request_card(text, data, use, at, pos):
    """Draws only a request the service accepted, never a refused or withdrawn call."""
    found = REQUEST_ASKED(text or "")
    if not found or not isinstance(data, dict) or data.get("withdraw"):
        return None
    # A chain gives its steps as a list, kept as it came; a request of one text
    # keeps its text.
    steps = data.get("steps")
    return {"role": "request", "id": found.group(1), "title": str(data.get("title") or ""),
            "steps": steps if isinstance(steps, list) else str(steps or ""), "blocking": data.get("blocking") is True,
            "use": use or "", "at": at, "pos": pos}


# The call of the person through the panel's server, by the name claude gives
# it. The card is drawn from the call: the line is what the phone was handed,
# and the answer says only whether anyone was called.
NOTIFY_TOOL = "mcp__aacpanel__notify"

# The tool squeezes the line and cuts it at this many characters before the
# push carries it.
MAX_CALL = 300


def call_card(data, use, at, pos):
    """Returns the card of a call of the person, or None for a call with no line.

    The line is squeezed and cut the way the tool does it, so the card says
    what the phone got. A call with no line is refused by the tool and stays
    a call, its refusal readable in its details.
    """
    text = data.get("text") if isinstance(data, dict) else None
    line = " ".join(text.split())[:MAX_CALL] if isinstance(text, str) else ""
    if not line:
        return None
    return {"role": "call", "text": line, "use": use or "", "at": at, "pos": pos}


def mark_outside(items, cwd):
    """Marks in every card of sent files the ones the reader cannot open.

    A session may send a file the reader does not open — a secret, say.
    Such a file did reach the human, so its card stays; but a tap on it would
    end in a refusal, and the row has to say so instead of promising an
    opening.
    """
    for item in items:
        if item.get("role") != "sent":
            continue
        for entry in item.get("files") or []:
            if sesstate.opens(entry.get("path"), cwd) is None:
                entry["outside"] = True
    return items


MAX_ASK_QUESTIONS = 8
MAX_ASK_TEXT = 400
MAX_ASK_ANSWERS = 12

ASK_REJECTED = ("reject", "doesn't want to proceed")


def ask_round(data, result, use, at, pos):
    """Returns a card for an answered question round: what was asked and what was picked."""
    questions = data.get("questions") if isinstance(data, dict) else None
    if not isinstance(questions, list) or not questions:
        return None

    status = ""
    answers = {}
    if isinstance(result, dict):
        if result.get("afkTimeoutMs") is not None:
            status = "afk"
        got = result.get("answers")
        if isinstance(got, dict):
            answers = got
    else:
        text = str(result or "")
        status = "rejected" if any(mark in text for mark in ASK_REJECTED) else "failed"

    rows = []
    for item in questions[:MAX_ASK_QUESTIONS]:
        if not isinstance(item, dict):
            continue
        text = cut(" ".join(str(item.get("question") or "").split()), MAX_ASK_TEXT)[0]
        if not text:
            continue
        row = {"text": text}
        header = cut(" ".join(str(item.get("header") or "").split()), 60)[0]
        if header:
            row["header"] = header
        picked = answers.get(item.get("question"))
        if not isinstance(picked, list):
            picked = [picked] if picked else []
        answer = [cut(" ".join(str(one).split()), MAX_ASK_TEXT)[0] for one in picked[:MAX_ASK_ANSWERS]]
        answer = [one for one in answer if one]
        if answer:
            row["answer"] = answer
        rows.append(row)
    if not rows:
        return None

    card = {"role": "asked", "use": use or "", "asked": rows, "at": at, "pos": pos}
    if status:
        card["status"] = status
    return card


def permit_row(answer, call):
    """Returns one line of a card of permissions: the call, what it was about and the answer.

    The call is what the transcript said about it, and None when the call lies
    before the piece being read: the line then names the tool the holder kept.
    The subject is one capped line, so the row says where its call stands, for
    the reader to open the whole of it.
    """
    call = call or {}
    row = {"tool": call.get("tool") or str(answer.get("tool") or "?"),
           "decision": answer["decision"]}
    if call.get("subject"):
        row["subject"] = call["subject"]
    if call.get("pos") is not None:
        row.update(pos=call["pos"], index=call["index"])
    if answer["decision"] == "allow" and answer.get("lasting") is True:
        row["lasting"] = True
    return row


def permit_card(rows, at, pos):
    """Returns a card for the permissions a person answered before the calls ran.

    One card per record: calls made together come back in one record, and
    the feed keeps one card of a kind per record.
    """
    return {"role": "permitted", "rows": rows, "at": at, "pos": pos}


def wake_item(text, at, pos):
    """Returns a feed item for an alarm firing."""
    body, trimmed = cut(text, MAX_TEXT)
    return {"role": "wake", "text": body, "cut": trimmed, "at": at, "pos": pos}
