"""Exercise the real release script with local Docker, curl and lock doubles."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


def images(app, web):
    return ("ghcr.io/kenniele/fitlog@sha256:" + app * 64,
            "ghcr.io/kenniele/fitlog-web@sha256:" + web * 64)


OLD = images("a", "b")
CURRENT = images("c", "d")
NEW = images("e", "f")


class ReleaseTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.deploy = self.root / "deploy"
        self.candidate = self.deploy / "releases" / ("3" * 40)
        self.candidate.mkdir(parents=True)
        (self.candidate / "compose.prod.yml").write_text("services: {}\n")
        (self.root / ".env").write_text("PUBLIC_BASE_URL=https://fitlog.example\n")
        self.trusted = self.root / "trusted"
        self.trusted.mkdir()
        for folder in (self.candidate, self.trusted):
            (folder / "release.sh").write_bytes(Path(__file__).with_name("release.sh").read_bytes())
        self.bin = self.root / "bin"
        self.bin.mkdir()
        self.log = self.root / "commands"
        for name in ("docker", "curl", "flock"):
            path = self.bin / name
            path.write_text('''#!/usr/bin/env python3
import os,sys,json
cmd=os.path.basename(sys.argv[0])
args=sys.argv[1:]
app,web=os.getenv("FITLOG_IMAGE"),os.getenv("FITLOG_WEB_IMAGE")
with open(os.environ["COMMAND_LOG"],"a") as log:
    log.write(json.dumps([cmd,args,app,web])+"\\n")
if os.getenv("FAIL_STAGE")==args[-1]:sys.exit(1)
if cmd=="docker":
    if args[:2]==["image","inspect"]:
        repo=args[2].split("@")[0].split(":")[0]
        print(repo+"@sha256:"+"9"*64)
        print(args[2])
    if "json" in args:
        print(json.dumps({"services":{
            "app":{"ports":[{"published":"18082"}],"image":app,
                   "environment":{"PUBLIC_BASE_URL":"https://fitlog.example"}},
            "web":{"image":web}}}))
if cmd=="curl":
    if os.getenv("UNHEALTHY")==app:sys.exit(22)
    if os.getenv("FAIL_STAGE")=="cold_web" and args[-1]=="https://fitlog.example/":
        if "--retry" not in args or int(args[args.index("--retry")+1]) < 1:
            sys.exit("HTTP 502: web not listening yet")
    if "authorization-server" in args[-1]:print(json.dumps({"issuer":"https://fitlog.example"}))
    elif "%{http_code}" in args:print("401",end="")
''')
            path.chmod(0o700)

    def history(self):
        for name, revision, refs in (("current", "2", CURRENT), ("previous", "1", OLD)):
            folder = self.deploy / "releases" / (revision * 40)
            folder.mkdir()
            (folder / "compose.prod.yml").write_text("services: {}\n")
            (folder / "release.sh").write_text("exit 99\n")
            for part, ref in zip(("app", "web"), refs):
                (folder / (part + ".digest")).write_text(ref + "\n")
            (self.deploy / name).symlink_to(folder)
        self.current = (self.deploy / "current").resolve()
        self.previous = (self.deploy / "previous").resolve()

    def exercise(self, refs=NEW, fail="", unhealthy=""):
        script = self.trusted if refs == ("--rollback",) else self.candidate
        env = dict(os.environ, PATH=str(self.bin)+os.pathsep+os.environ["PATH"],
                   COMMAND_LOG=str(self.log), FAIL_STAGE=fail, UNHEALTHY=unhealthy)
        result = subprocess.run(["bash", str(script / "release.sh"), str(self.root), *refs],
                                env=env, capture_output=True, text=True, timeout=30)
        self.calls = [json.loads(x) for x in self.log.read_text().splitlines()] if self.log.exists() else []
        self.starts = [(app, web) for _, args, app, web in self.calls if "up" in args and "app" in args]
        for _, args, _, _ in self.calls:
            self.assertFalse(set(args) & {"down", "--remove-orphans", "caddy", "prune"})
        return result

    def test_digest_deploy_uses_requested_pair_even_if_other_digests_are_first(self):
        self.history()
        result = self.exercise()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.starts, [NEW])
        self.assertEqual((self.candidate / "app.digest").read_text().strip(), NEW[0])
        self.assertEqual((self.candidate / "web.digest").read_text().strip(), NEW[1])
        self.assertEqual((self.deploy / "current").resolve(), self.candidate)
        self.assertEqual((self.deploy / "previous").resolve(), self.current)
        args = [call[1] for call in self.calls]
        self.assertLess(next(i for i, a in enumerate(args) if a[-1]=="migrate"),
                        next(i for i, a in enumerate(args) if "up" in a and "app" in a))
        self.assertTrue(any("fitlog.example:443:127.0.0.1" in a for a in args))

    def test_web_can_finish_starting_after_compose_returns(self):
        self.history()
        for refs in (NEW, ("--rollback",)):
            result = self.exercise(refs, fail="cold_web")
            self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.starts, [NEW, CURRENT])

    def test_failed_migration_does_not_replace_app(self):
        result = self.exercise(fail="migrate")
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse((self.deploy / "current").is_symlink())
        self.assertFalse(self.starts)

    def test_mixed_revisions_rejected_before_docker(self):
        result = self.exercise(("ghcr.io/kenniele/fitlog:" + "a"*40, "ghcr.io/kenniele/fitlog-web:" + "c"*40))
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(any(c[0] == "docker" for c in self.calls))

    def test_failed_deploy_restores_current_pair_and_links(self):
        self.history()
        result = self.exercise(unhealthy=NEW[0])
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.starts, [NEW, CURRENT])
        self.assertEqual((self.deploy / "current").resolve(), self.current)
        self.assertEqual((self.deploy / "previous").resolve(), self.previous)

    def test_rollback_uses_local_images_and_swaps_links_after_smoke(self):
        self.history()
        result = self.exercise(("--rollback",))
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.calls[0][0], "flock")
        self.assertEqual(self.starts, [OLD])
        self.assertEqual((self.deploy / "current").resolve(), self.previous)
        self.assertEqual((self.deploy / "previous").resolve(), self.current)
        self.assertTrue(any(cmd == "curl" and args[-1].endswith("/mcp") for cmd,args,_,_ in self.calls))
        for _, args, _, _ in self.calls:
            self.assertFalse(set(args) & {"pull", "postgres", "migrate", "pg_dump", "run"})
            if "up" in args:
                self.assertIn(str(self.previous / "compose.prod.yml"), args)
                self.assertIn("--no-deps", args)
                self.assertEqual(args[args.index("--pull")+1], "never")

    def test_failed_rollback_restores_original_and_keeps_links(self):
        self.history()
        result = self.exercise(("--rollback",), unhealthy=OLD[0])
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.starts, [OLD, CURRENT])
        self.assertTrue(any(cmd=="curl" and app==CURRENT[0] for cmd,_,app,_ in self.calls))
        self.assertEqual((self.deploy / "current").resolve(), self.current)
        self.assertEqual((self.deploy / "previous").resolve(), self.previous)

    def test_unavailable_rollback_image_does_not_replace_app(self):
        self.history()
        result = self.exercise(("--rollback",), fail=OLD[0])
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(self.starts)

    def test_foreign_image_rejected_before_rollback(self):
        self.history()
        (self.previous / "web.digest").write_text(OLD[0])
        self.assertNotEqual(self.exercise(("--rollback",)).returncode, 0)
        self.assertFalse(self.starts)

    def test_previous_cannot_escape_releases(self):
        self.history()
        moved = self.root / self.previous.name
        self.previous.rename(moved)
        self.previous.symlink_to(moved)
        self.assertNotEqual(self.exercise(("--rollback",)).returncode, 0)
        self.assertFalse(self.starts)


if __name__ == "__main__":
    unittest.main()
