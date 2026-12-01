"""Helpers shared by the Docker end-to-end scripts: run commands and drive a
pseudo-terminal that answers the queries Jara's interface sends."""
import fcntl
import os
from pathlib import Path
import pty
import select
import signal
import struct
import subprocess
import termios
import time

ROOT = Path(__file__).resolve().parents[1]


def run(*args, timeout=30, **kwargs):
    result = subprocess.run(args, text=True, capture_output=True, timeout=timeout, **kwargs)
    if result.returncode:
        raise RuntimeError(f"{args!r}: {result.stdout}\n{result.stderr}")
    return result.stdout.strip()


class Terminal:
    def __init__(self, argv, cwd, env):
        self.master, slave = pty.openpty()
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 40, 120, 0, 0))
        self.process = subprocess.Popen(argv, cwd=cwd, env=env, stdin=slave,
                                        stdout=slave, stderr=slave, start_new_session=True)
        os.close(slave)
        self.output = b""
        self.color_answered = False

    def drain(self):
        while select.select([self.master], [], [], 0)[0]:
            try:
                data = os.read(self.master, 65536)
            except OSError:
                break
            if not data:
                break
            self.output += data
            if not self.color_answered and b"\x1b]11;?\x1b\\" in self.output:
                os.write(self.master, b"\x1b]11;rgb:1212/3434/5656\x1b\\")
                self.color_answered = True
            if b"\x1b[6n" in data:
                os.write(self.master, b"\x1b[1;1R")
            if b"\x1b[c" in data:
                os.write(self.master, b"\x1b[?1;2c")
            if b"\x1b[>c" in data:
                os.write(self.master, b"\x1b[>0;1;0c")

    def send(self, data):
        os.write(self.master, data)

    def close(self, abrupt=False):
        if self.process.poll() is None:
            if abrupt:
                os.killpg(self.process.pid, signal.SIGKILL)
            else:
                self.send(b"/detach\r")  # leave the Jara session running
            try:
                self.process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                os.killpg(self.process.pid, signal.SIGKILL)
                self.process.wait(timeout=5)
                os.close(self.master)
                raise AssertionError("/detach did not end the Jara window")
        os.close(self.master)
