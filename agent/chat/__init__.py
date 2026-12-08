#!/usr/bin/env python3
"""Chat of a session, claude, codex or agy: transcript parsing and windowed delivery over a socket."""
import os

import paths

SOCKET_DIR = os.environ.get("AACP_CHAT_DIR", paths.state("chat"))
SOCKET_NAME = "chat.sock"

PROJECTS_DIR = os.environ.get("AACP_CLAUDE_PROJECTS")

from .cards import (ASK_REJECTED, MAX_ASK_ANSWERS, MAX_ASK_QUESTIONS,  # noqa: E402,F401
                    MAX_ASK_TEXT, artifact_card, ask_round, wake_item)
from .disk import (MAX_FILE, MAX_FILES, MAX_MEDIA, MAX_PROBE, MAX_RAW, MAX_WINDOW,  # noqa: E402,F401
                   TASK_ID_RE, TASK_TAIL, attach_files, as_is, is_exec,
                   media_of, named_files, read_file, read_raw, task_output,
                   trim_utf8)
from .harness import (COMMAND_RE, NOTES, PANEL_NOTE, SKIP, TASK_FIELD_RE,  # noqa: E402,F401
                      TASK_NOTE_RE, classify, service, strip_panel_note, task_done)
from .limits import (DEFAULT_LIMIT, MAX_ARG, MAX_ARGS, MAX_FULL_TEXT, MAX_LIMIT,  # noqa: E402,F401
                     MAX_RESULT, MAX_TEXT, cut)
from .locate import (SUBAGENT_ID_RE, UUID_RE, agy_path, claude_path, dirs_for,  # noqa: E402,F401
                     profile_dirs, record_cwd, subagent_path, title,
                     transcript_cwd, transcript_path)
from .mail import MAIL_ATTR_RE, MAIL_RE, agent_mail, mails  # noqa: E402,F401
from .queue import Pending, delivered  # noqa: E402,F401
from .records import parse  # noqa: E402,F401
from .server import (MAX_REQUEST, answer, archive_index, handle, listen,  # noqa: E402,F401
                     observe_names, serve, worker)
from .spots import TEXT_ROLES, blocks_of, call, image, text, tool_result  # noqa: E402,F401
from .tail import (FIRST_SPAN, KEEP_SPANS, MAX_PIECES, OVERLAP, PIECES,  # noqa: E402,F401
                   SPAN_STEP, STAMP, Cache, Piece, Stream, View)
from .tools import ARG_KEYS, TOOL_KINDS, one_line, tool_arg, tool_kind, tool_label  # noqa: E402,F401
from .uploads import (UPLOAD_MEDIA, attach_uploads, files_dir, picture,  # noqa: E402,F401
                      upload, uploads_in)
from .window import feed  # noqa: E402,F401
