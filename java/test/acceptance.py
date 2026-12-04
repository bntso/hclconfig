"""Exercise the packaged JAR in fresh JVMs on the current host."""
import hashlib
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
import tempfile
import zipfile

jar = Path(sys.argv[1]).resolve()
root = Path(__file__).resolve().parents[2]
with tempfile.TemporaryDirectory(prefix="hclconfig test ") as temp:
    work = Path(temp)
    home = work / "user home"
    config = work / "app config.hcl"
    shutil.copyfile(root / "testdata/export.hcl", config)
    subprocess.run(["javac", "--release", "17", "-encoding", "UTF-8", "-cp", jar, "-d", work,
                    root / "java/test/Acceptance.java"], check=True)
    env = dict(os.environ, HCLCONFIG_KEY="A" * 43 + "=", HCLCONFIG_TEST_ENV="example")
    cmd = ["java", f"-Duser.home={home}", "-cp", os.pathsep.join(map(str, [jar, work])), "Acceptance", config]
    def load(*extra, child_env=env):
        subprocess.run(cmd + list(extra), env=child_env, check=True)

    print("First extraction", flush=True)
    load()
    name = "hclconfig.exe" if os.name == "nt" else "hclconfig"
    helper, = home.rglob(name)
    host_os = {"Linux":"linux", "Darwin":"darwin", "Windows":"windows"}[platform.system()]
    host_arch = {"x86_64":"amd64","amd64":"amd64","arm64":"arm64","aarch64":"arm64"}[platform.machine().lower()]
    assert helper.parent.name == f"{host_os}-{host_arch}"
    with zipfile.ZipFile(jar) as package:
        expected = package.read(f"native/{helper.parent.name}/{name}.sha256").decode()
    assert hashlib.sha256(helper.read_bytes()).hexdigest() == expected
    timestamp = helper.stat().st_mtime_ns
    print("Cached load in fresh JVM", flush=True)
    load()
    assert helper.stat().st_mtime_ns == timestamp
    helper.write_bytes(b"damaged")
    load()
    assert hashlib.sha256(helper.read_bytes()).hexdigest() == expected
    override = work / name
    shutil.copy2(helper, override)
    shutil.rmtree(home)
    load(override, child_env=dict(env, HCLCONFIG_KEY="incorrect"))
    assert not home.exists()
    children = [subprocess.Popen(cmd, env=env) for _ in range(4)]
    assert [child.wait(timeout=120) for child in children] == [0]*4
    for source, key, message in [
        ('invalid = "fixture-secret" ???', env["HCLCONFIG_KEY"], "invalid HCL"),
        ("x = y\ny = x", "", "circular dependency"),
        ('x = 2\nx {}', "", "share a name"),
        ('block {\n x = 2\n x {}\n}', "", "share a name"),
        (config.read_text(encoding="utf-8"), "", "no encryption key"),
        (config.read_text(encoding="utf-8"), "B"*43+"=", "decrypting CIPHER"),
        (config.read_text(encoding="utf-8") + "\nbroken = secret + 1", env["HCLCONFIG_KEY"], "evaluation failed")
    ]:
        bad = work / "broken.hcl"
        bad.write_text(source, encoding="utf-8")
        for args in [[], ["--format", "yaml"], ["--format", "properties"]]:
            p = subprocess.run([helper, "read", *args, bad], capture_output=True,
                               env=dict(env, HCLCONFIG_KEY=key))
            assert p.returncode and not p.stdout and message.encode() in p.stderr
            assert str(bad).encode() in p.stderr and b"fixture-secret" not in p.stderr
            assert not key or key.encode() not in p.stderr
