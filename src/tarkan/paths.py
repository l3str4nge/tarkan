"""Where tarkan keeps the user's files."""

import os
from pathlib import Path


def home() -> Path:
    """The user's tarkan directory: $TARKAN_HOME, or ~/.tarkan."""
    return Path(os.environ.get("TARKAN_HOME") or Path.home() / ".tarkan")
