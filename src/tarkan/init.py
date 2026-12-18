"""tarkan init: create the user's directory with a starter config."""

from importlib.resources import files
from pathlib import Path

DIRECTORIES = (
    "agents",           # one directory per agent
    "blocks/access",    # own access blocks, e.g. jira.yaml
    "blocks/services",  # own service blocks, e.g. mysql.yaml
    "var",              # generated: substrate, kubeconfig, state, logs
)


def init(home: Path) -> list[Path]:
    """Create what is missing in home and return it. Never changes existing files."""
    created = []
    for name in DIRECTORIES:
        directory = home / name
        if not directory.is_dir():
            directory.mkdir(parents=True)
            created.append(directory)

    starter_files = {
        "config.yaml": files("tarkan").joinpath("starter/config.yaml").read_text(),
        # The home can be a private git repo; var/ holds the kubeconfig.
        ".gitignore": "var/\n",
    }
    for name, content in starter_files.items():
        path = home / name
        if not path.exists():
            path.write_text(content)
            created.append(path)
    return created
