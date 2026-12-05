import re
import subprocess
import sys


def stable_tags(*options):
    tags = subprocess.check_output(["git", "tag", "--list", *options], text=True)
    for tag in tags.splitlines():
        match = re.fullmatch(r"v([0-9]+)\.([0-9]+)\.([0-9]+)", tag)
        if match:
            yield tuple(map(int, match.groups())), tag


def release_version(commit):
    existing = max(stable_tags("--points-at", commit), default=None)
    if existing:
        return existing[1]

    version = subprocess.check_output(["git", "show", f"{commit}:VERSION"], text=True).strip()
    match = re.fullmatch(r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)", version)
    if match is None:
        raise SystemExit("VERSION must contain MAJOR.MINOR, for example 0.7")

    series = tuple(map(int, match.groups()))
    latest = max(stable_tags(), default=None)
    patch = 0
    if latest is not None:
        latest_parts, latest_tag = latest
        if series < latest_parts[:2]:
            raise SystemExit(f"VERSION {version} is older than the latest stable tag {latest_tag}")
        if series == latest_parts[:2]:
            patch = latest_parts[2] + 1
    return f"v{version}.{patch}"


if __name__ == "__main__":
    print(release_version(sys.argv[1]))
