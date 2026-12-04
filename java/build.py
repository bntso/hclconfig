"""Build the portable JAR with Go and Java 17+."""
import argparse
import hashlib
import os
from pathlib import Path
import subprocess
import tempfile
import zipfile

root = Path(__file__).resolve().parents[1]
parser = argparse.ArgumentParser()
parser.add_argument("--version", default="dev")
parser.add_argument("--output", type=Path, default=root / "java/build/hclconfig.jar")
args = parser.parse_args()
args.output.parent.mkdir(parents=True, exist_ok=True)
with tempfile.TemporaryDirectory(dir=args.output.parent) as temp:
    stage = Path(temp)
    classes = stage / "classes"
    classes.mkdir()
    subprocess.run(["javac", "--release", "17", "-d", classes,
                    *(root / "java/src").rglob("*.java")], check=True)
    with zipfile.ZipFile(stage / "library.jar", "w", zipfile.ZIP_DEFLATED, compresslevel=9) as jar:
        for path in classes.rglob("*.class"):
            jar.write(path, path.relative_to(classes))
        jar.writestr("native/version", args.version)
        for system in ["linux", "darwin", "windows"]:
            for arch in ["amd64", "arm64"]:
                filename = "hclconfig.exe" if system == "windows" else "hclconfig"
                resource = f"native/{system}-{arch}/{filename}"
                binary = stage / filename
                subprocess.run(["go", "build", "-trimpath", "-ldflags=-s -w", "-o", binary,
                                "./cmd/hclconfig"], cwd=root, check=True,
                               env=dict(os.environ, CGO_ENABLED="0", GOOS=system, GOARCH=arch))
                jar.write(binary, resource)
                jar.writestr(resource + ".sha256", hashlib.sha256(binary.read_bytes()).hexdigest())
                print(resource, binary.stat().st_size, flush=True)
    (stage / "library.jar").replace(args.output)
print(args.output, args.output.stat().st_size)
