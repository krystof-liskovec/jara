#!/usr/bin/env python3
"""v2 phase 1 end to end, with real OpenSSH in Docker: a control plane, two
workers and a client join with codes, show online, go offline when killed,
come back by themselves, and stop for good when revoked. Machine keys cannot
open a shell. No credentials or model calls.

    python3 scripts/cp_e2e.py          (needs Docker; builds the images)
"""
import re
import subprocess
import sys
import tempfile
import time
import uuid
from pathlib import Path

from e2e_support import ROOT, run

PREFIX = "jara-cp-e2e-" + uuid.uuid4().hex[:6]
CP_IMAGE, WORKER_IMAGE, RELEASE_IMAGE = "jara-cp-e2e", "jara-worker-e2e", "jara-release-e2e"
RELEASE = "9.9.9-e2e"


def docker(*args, timeout=60, check=True):
    result = subprocess.run(["docker", *args], text=True, capture_output=True, timeout=timeout)
    if check and result.returncode:
        raise RuntimeError(f"docker {' '.join(args)}: {result.stdout}\n{result.stderr}")
    return result.stdout.strip()


def cp(*args, timeout=30):
    return docker("exec", "-u", "cp", f"{PREFIX}-cp", "jara", "cp", *args, timeout=timeout)


def invite(role, name):
    out = cp("invite", f"--{role}", "--name", name)
    match = re.search(r"jara2\.[A-Za-z0-9_-]+", out)
    if not match:
        raise RuntimeError("no invite code in: " + out)
    return match.group(0)


def machines(column=2):
    states = {}
    for line in cp("machines").splitlines()[1:]:
        fields = line.split()
        states[fields[0]] = fields[column]
    return states


def upgrade_control_plane():
    """Builds Jara as RELEASE and upgrades the control plane to it, which
    publishes it for the workers."""
    docker("build", "-q", "-f", str(ROOT / "deploy/worker/Dockerfile"), "--target", "build",
           "--build-arg", "JARA_RELEASE=" + RELEASE, "-t", RELEASE_IMAGE, str(ROOT), timeout=900)
    container = docker("create", RELEASE_IMAGE)
    try:
        with tempfile.TemporaryDirectory(prefix="jara-release-") as temp:
            binary = Path(temp) / "jara"
            docker("cp", f"{container}:/out/jara", str(binary))
            docker("cp", str(binary), f"{PREFIX}-cp:/tmp/jara-release")
    finally:
        docker("rm", container, check=False)
    print(cp("upgrade", RELEASE, "/tmp/jara-release", timeout=180))


def wait_for(what, check, timeout=90):
    deadline = time.time() + timeout
    while time.time() < deadline:
        if check():
            print("ok:", what)
            return
        time.sleep(1)
    raise RuntimeError(f"timed out waiting until {what}; machines: {machines()}")


def start_machine(name, code, role="worker"):
    args = ["run", "-d", "--name", f"{PREFIX}-{name}", "--network", PREFIX,
            "-v", f"{PREFIX}-{name}:/var/lib/jara", "-e", "JARA_JOIN_CODE=" + code]
    if role == "client":  # a workstation: joins, then its Jara daemon keeps the link
        args += ["--entrypoint", "/bin/sh", WORKER_IMAGE, "-c", 'jara join "$JARA_JOIN_CODE" --no-service && exec jara daemon run']
    else:
        args.append(WORKER_IMAGE)
    docker(*args)


def main():
    print("building images…")
    docker("build", "-q", "-f", str(ROOT / "deploy/cp/Dockerfile"), "-t", CP_IMAGE, str(ROOT), timeout=900)
    docker("build", "-q", "-f", str(ROOT / "deploy/worker/Dockerfile"), "-t", WORKER_IMAGE, str(ROOT), timeout=900)
    docker("network", "create", PREFIX)
    try:
        with tempfile.TemporaryDirectory(prefix="jara-cp-e2e-") as temp:
            owner = Path(temp) / "owner"
            run("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(owner))
            docker("run", "-d", "--name", f"{PREFIX}-cp", "--network", PREFIX, "--network-alias", "cp",
                   "-p", "127.0.0.1::22", "-e", "JARA_CP_ADDRESS=cp:22",
                   "-v", f"{owner}.pub:/run/secrets/authorized_keys:ro", CP_IMAGE)
            port = docker("port", f"{PREFIX}-cp", "22").split(":")[-1]
            wait_for("the control plane answers", lambda: docker("exec", "-u", "cp", f"{PREFIX}-cp", "jara", "cp", "machines", check=False) != "")
            try:
                exercise(owner, port)
            except Exception:
                dump_logs()
                raise
    finally:
        names = docker("ps", "-aq", "--filter", f"name={PREFIX}", check=False).split()
        if names:
            docker("rm", "-f", *names, check=False)
        volumes = docker("volume", "ls", "-q", "--filter", f"name={PREFIX}", check=False).split()
        if volumes:
            docker("volume", "rm", *volumes, check=False)
        docker("network", "rm", PREFIX, check=False)


def dump_logs():
    """Prints the end of each container's log, to see why a check failed."""
    for name in docker("ps", "-a", "--format", "{{.Names}}", "--filter", f"name={PREFIX}", check=False).split():
        logs = subprocess.run(["docker", "logs", "--tail", "30", name], text=True, capture_output=True)
        print(f"--- {name}\n{logs.stdout}{logs.stderr}", file=sys.stderr)


def exercise(owner, port):
    # The owner's key logs in normally and reaches the CLI.
    ssh = ["ssh", "-F", "none", "-i", str(owner), "-o", "IdentitiesOnly=yes", "-o", "StrictHostKeyChecking=no",
           "-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR", "-p", port, "cp@127.0.0.1"]
    # sshd starts after the control plane does.
    wait_for("the owner's key logs in", lambda: subprocess.run([*ssh, "jara cp machines"], capture_output=True, timeout=30).returncode == 0)

    start_machine("w1", invite("worker", "w1"))
    start_machine("w2", invite("worker", "w2"))
    start_machine("laptop", invite("client", "laptop"), role="client")
    wait_for("two workers and a client are online",
             lambda: machines() == {"w1": "online", "w2": "online", "laptop": "online"})

    # The image is stamped with the recipe it was built from, which is the one
    # its Jara belongs with: the workers do not show "image outdated".
    stamp = docker("exec", f"{PREFIX}-w1", "cat", "/etc/jara/worker-image").strip()
    if not stamp or stamp != docker("exec", f"{PREFIX}-w1", "jara", "_worker-image").strip():
        raise RuntimeError(f"the worker image's stamp {stamp!r} does not match its Jara")

    # A machine key runs only the link, never a command of its own choosing.
    out = docker("exec", f"{PREFIX}-w1", "timeout", "10", "ssh", "-F", "none", "-i", "/var/lib/jara/machine/machine_ed25519",
                 "-o", "IdentitiesOnly=yes", "-o", "UserKnownHostsFile=/var/lib/jara/machine/known_hosts",
                 "-o", "BatchMode=yes", "-p", "22", "cp@cp", "echo shell-$((6*7))", check=False, timeout=30)
    if "shell-42" in out:
        raise RuntimeError("a machine key ran a shell command")
    print("ok: a machine key cannot run commands")

    # A worker accepts nothing inbound: no TCP socket listening beyond
    # loopback (Docker's own resolver listens on 127.0.0.11), and no sshd.
    def reachable(line):
        fields = line.split()
        if len(fields) < 4 or fields[3] != "0A":
            return False
        address = fields[1].split(":")[0]
        loopback = address.endswith("7F") if len(address) == 8 else address == "0" * 24 + "01000000"
        return not loopback
    for name in ("w1", "w2"):
        listening = [line for line in docker("exec", f"{PREFIX}-{name}", "cat", "/proc/net/tcp", "/proc/net/tcp6").splitlines()
                     if reachable(line)]
        if listening:
            raise RuntimeError(f"{name} listens on TCP: {listening}")
        if docker("exec", f"{PREFIX}-{name}", "sh", "-c", "command -v sshd || true"):
            raise RuntimeError(f"{name} has sshd")
    print("ok: workers listen on nothing")

    # The owner reaches a worker's shell through the control plane alone.
    shell = subprocess.run(["docker", "exec", "-i", "-u", "cp", f"{PREFIX}-cp", "jara", "cp", "shell", "w1"],
                           input="echo shell-$((6*7)) on $(hostname); exit\n", text=True, capture_output=True, timeout=60)
    if "shell-42 on" not in shell.stdout:
        raise RuntimeError(f"the shell on w1 printed {shell.stdout!r} {shell.stderr!r}")
    print("ok: a shell on a worker through the control plane")

    # A used code does not work twice.
    code = invite("worker", "w3")
    start_machine("w3", code)
    wait_for("w3 is online", lambda: machines().get("w3") == "online")
    start_machine("w3b", code)
    wait_for("a reused code is refused",
             lambda: "refused" in docker("logs", f"{PREFIX}-w3b", check=False, timeout=10) + subprocess.run(
                 ["docker", "logs", f"{PREFIX}-w3b"], text=True, capture_output=True).stderr, timeout=60)

    # A killed worker goes offline, and comes back by itself when restarted.
    docker("kill", f"{PREFIX}-w1")
    wait_for("the killed worker is offline", lambda: machines().get("w1") == "offline", timeout=60)
    docker("start", f"{PREFIX}-w1")
    wait_for("the restarted worker is online again", lambda: machines().get("w1") == "online")

    # The control plane restarts: every machine relinks by itself.
    docker("restart", f"{PREFIX}-cp", timeout=60)
    wait_for("every machine relinks after a control plane restart",
             lambda: all(machines().get(n) == "online" for n in ("w1", "w2", "laptop", "w3")), timeout=120)

    # The control plane upgrades itself inside its running container; the
    # release then reaches every worker, which restarts into it inside its
    # running container; the client is only offered it.
    client_version = machines(3)["laptop"]
    started = docker("inspect", "-f", "{{.State.StartedAt}}", f"{PREFIX}-w1")
    cp_started = docker("inspect", "-f", "{{.State.StartedAt}}", f"{PREFIX}-cp")
    upgrade_control_plane()
    if docker("inspect", "-f", "{{.State.StartedAt}}", f"{PREFIX}-cp") != cp_started:
        raise RuntimeError("the control plane's container restarted for the upgrade")
    wait_for("every worker runs the release",
             lambda: all(machines(3).get(n) == RELEASE and machines().get(n) == "online" for n in ("w1", "w2", "w3")),
             timeout=240)
    if docker("inspect", "-f", "{{.State.StartedAt}}", f"{PREFIX}-w1") != started:
        raise RuntimeError("the worker's container restarted for the update")
    if machines(3)["laptop"] != client_version:
        raise RuntimeError("the control plane updated a client")
    wait_for("the client is offered the release", lambda: RELEASE in docker(
        "exec", f"{PREFIX}-laptop", "cat", "/var/lib/jara/machine/release.json", check=False), timeout=30)
    print(cp("release"))

    # A revoked worker stops and forgets the control plane.
    cp("machines", "revoke", "w2")
    wait_for("the revoked worker exits",
             lambda: docker("inspect", "-f", "{{.State.Running}}", f"{PREFIX}-w2") == "false", timeout=60)
    logs = subprocess.run(["docker", "logs", f"{PREFIX}-w2"], text=True, capture_output=True).stderr
    if "revoked" not in logs:
        raise RuntimeError("the revoked worker did not say why:\n" + logs)
    if machines().get("w2") != "revoked":
        raise RuntimeError(f"w2 is not shown revoked: {machines()}")
    print("ok: a revoked worker stops")
    print(cp("audit"))
    print("PASS")


if __name__ == "__main__":
    try:
        main()
    except Exception as error:  # noqa: BLE001
        print("FAIL:", error, file=sys.stderr)
        sys.exit(1)
