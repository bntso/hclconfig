"""Build release archives or smoke-test the archive for the current runner."""

import hashlib
import os
from pathlib import Path
import platform
import subprocess
import sys
import tarfile
import tempfile
import zipfile


PLATFORMS = {
    (os_name, arch): (
        f"hclconfig-{os_name}-{arch}" + (".zip" if os_name == "windows" else ".tar.gz"),
        "hclconfig.exe" if os_name == "windows" else "hclconfig",
    )
    for os_name in ("linux", "darwin", "windows")
    for arch in ("amd64", "arm64")
}


def checksum(path):
    with path.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


def checksum_manifest(directory):
    return "".join(
        f"{checksum(directory / archive)}  {archive}\n"
        for archive, _ in sorted(PLATFORMS.values())
    )


def package(directory):
    directory.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory() as temp:
        for (os_name, arch), (archive, filename) in PLATFORMS.items():
            binary = Path(temp) / filename
            env = {**os.environ, "GOOS": os_name, "GOARCH": arch, "CGO_ENABLED": "0"}
            subprocess.run(
                ["go", "build", "-trimpath", "-o", binary, "./cmd/hclconfig"],
                env=env,
                check=True,
            )
            if os_name == "windows":
                with zipfile.ZipFile(directory / archive, "w", zipfile.ZIP_DEFLATED) as output:
                    output.write(binary, filename)
            else:
                binary.chmod(0o755)
                with tarfile.open(directory / archive, "w:gz") as output:
                    output.add(binary, arcname=filename)
    (directory / "SHA256SUMS").write_text(checksum_manifest(directory), encoding="ascii")


def accept(directory):
    if (directory / "SHA256SUMS").read_text(encoding="ascii") != checksum_manifest(directory):
        raise SystemExit("Archive checksums do not match SHA256SUMS")
    os_name = platform.system().lower()
    arch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}[
        platform.machine().lower()
    ]
    archive, filename = PLATFORMS[os_name, arch]
    with tempfile.TemporaryDirectory() as temp:
        binary = Path(temp) / filename
        if os_name == "windows":
            with zipfile.ZipFile(directory / archive) as source:
                if source.namelist() != [filename] or source.getinfo(filename).is_dir():
                    raise SystemExit(f"Unexpected layout in {archive}")
                binary.write_bytes(source.read(filename))
        else:
            with tarfile.open(directory / archive, "r:gz") as source:
                members = source.getmembers()
                if (len(members) != 1 or members[0].name != filename
                        or not members[0].isfile() or members[0].mode & 0o111 != 0o111):
                    raise SystemExit(f"Unexpected layout or permissions in {archive}")
                with source.extractfile(members[0]) as executable:
                    binary.write_bytes(executable.read())
                binary.chmod(members[0].mode)
        help_result = subprocess.run([binary, "run", "--help"], capture_output=True, text=True)
        help_text = help_result.stdout + help_result.stderr
        if help_result.returncode != 0 or "Usage: hclconfig run" not in help_text:
            raise SystemExit(f"Unexpected run --help result: {help_text}")
        read_result = subprocess.run([binary, "read"], capture_output=True, text=True)
        if read_result.returncode != 1 or "unknown command: read" not in read_result.stderr:
            raise SystemExit(f"Unexpected read result: {read_result.stdout}{read_result.stderr}")
    print(f"Verified {archive} and all six archive checksums")


if __name__ == "__main__":
    if len(sys.argv) != 3 or sys.argv[1] not in ("build", "accept"):
        raise SystemExit("Usage: python scripts/package-cli.py {build|accept} DIRECTORY")
    action = package if sys.argv[1] == "build" else accept
    action(Path(sys.argv[2]))
