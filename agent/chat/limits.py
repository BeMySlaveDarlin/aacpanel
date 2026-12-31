"""Feed limits and honest truncation."""


MAX_TEXT = 16 * 1024
# Ceiling for one message or thinking row fetched on demand: keeps the reply
# well under the service's socket cap even for multi-byte or heavily escaped
# text, while refusing to pull an unbounded blob into memory.
MAX_FULL_TEXT = 1024 * 1024
# What one call was called with is fetched on demand too, and a command that
# writes a file carries the whole of it.
MAX_ARGS = MAX_FULL_TEXT
MAX_ARG = 200
MAX_NOTE = 1024
MAX_RESULT = 24 * 1024
DEFAULT_LIMIT = 40
MAX_LIMIT = 200


def cut(text, limit):
    """Truncates the text to the limit and reports whether it was cut."""
    if len(text) <= limit:
        return text, False
    return text[:limit], True
