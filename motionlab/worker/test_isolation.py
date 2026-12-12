"""Run in a native Linux container; enforcement is scoped to the child process."""

import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


@unittest.skipUnless(sys.platform == "linux", "Linux kernel controls")
class LinuxIsolation(unittest.TestCase):
    def test_decoders_inherit_network_and_file_limits(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory) / "artifacts"
            root.mkdir()
            sibling = Path(directory) / "separate-data"
            sibling.write_text("test-only")
            program = r"""
import errno,os,resource,socket,subprocess,sys
from pathlib import Path
from motionlab.worker.isolation import apply,reset_cpu_budget
active=apply()
reset_cpu_budget()
assert resource.getrlimit(resource.RLIMIT_NOFILE)[1]<=256
assert resource.getrlimit(resource.RLIMIT_FSIZE)[1]<=512*1024**2
assert resource.getrlimit(resource.RLIMIT_CORE)[1]==0
assert resource.getrlimit(resource.RLIMIT_AS)[1]<=4*1024**3
local,peer=socket.socketpair()
peer.send(b'local')
assert local.recv(5)==b'local'
local.close();peer.close()
for domain in (socket.AF_INET,socket.AF_INET6):
    for kind in (socket.SOCK_STREAM,socket.SOCK_DGRAM):
        try: socket.socket(domain,kind)
        except OSError as exc: assert exc.errno==errno.EPERM
        else: raise AssertionError('remote socket allowed')
root=Path(os.environ['MOTION_LAB_ROOT'])
(root/'test-output').write_text('private')
if active:
    try: (root.parent/'separate-data').read_text()
    except PermissionError: pass
    else: raise AssertionError('sibling volume readable')
print('landlock=' + ('enabled' if active else 'unavailable'),flush=True)
child = subprocess.run([sys.executable,"-c","import socket; socket.socket(socket.AF_INET,socket.SOCK_STREAM)"],capture_output=True,text=True)
assert child.returncode != 0 and "PermissionError" in child.stderr

"""
            result = subprocess.run(
                [sys.executable, "-c", program],
                capture_output=True,
                text=True,
                env=dict(os.environ, MOTION_LAB_ROOT=str(root)),
            )
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn("landlock=", result.stdout)
