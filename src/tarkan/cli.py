"""Command line entry point: one subparser per command."""

import argparse
import sys

from tarkan import paths
from tarkan.init import init


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        prog="tarkan", description="Build and run sandboxed AI agents from config blocks."
    )
    commands = parser.add_subparsers(dest="command", required=True, metavar="COMMAND")
    commands.add_parser("init", help="create the tarkan home directory (~/.tarkan)")
    args = parser.parse_args(argv)

    try:
        if args.command == "init":
            return run_init()
    except OSError as err:
        print(f"error: {err}", file=sys.stderr)
        return 1
    return 0


def run_init() -> int:
    home = paths.home()
    created = init(home)
    for path in created:
        print(f"  created  {path}")
    print(f"{home} is ready" if created else f"{home} was already set up, nothing changed")
    return 0
