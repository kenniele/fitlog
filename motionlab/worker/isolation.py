"""Linux kernel controls for the long-lived private decoder process and its children."""

import ctypes as C
import errno
import math
import os
import resource
import socket
import sys
from pathlib import Path


class SandboxError(RuntimeError):
    pass


def checked(value: int) -> int:
    if value < 0:
        raise SandboxError("worker_sandbox_unavailable")
    return value


class ArgComparison(C.Structure):
    _fields_ = [("arg", C.c_uint), ("op", C.c_uint), ("datum_a", C.c_uint64), ("datum_b", C.c_uint64)]


def deny_network(seccomp) -> None:
    # libseccomp resolves native syscall numbers independently of x86_64/arm64.
    seccomp.seccomp_init.argtypes = [C.c_uint32]
    seccomp.seccomp_init.restype = C.c_void_p
    seccomp.seccomp_rule_add_array.argtypes = [
        C.c_void_p,
        C.c_uint32,
        C.c_int,
        C.c_uint,
        C.POINTER(ArgComparison),
    ]
    seccomp.seccomp_load.argtypes = [C.c_void_p]
    seccomp.seccomp_release.argtypes = [C.c_void_p]
    rule = seccomp.seccomp_init(0x7FFF0000)  # SCMP_ACT_ALLOW
    if not rule:
        raise SandboxError("worker_sandbox_unavailable")
    try:
        deny = 0x00050000 | errno.EPERM
        for name in (b"socket", b"socketpair"):
            number = checked(seccomp.seccomp_syscall_resolve_name(name))
            nonlocal_family = ArgComparison(0, 1, socket.AF_UNIX, 0)  # SCMP_CMP_NE
            checked(seccomp.seccomp_rule_add_array(rule, deny, number, 1, C.byref(nonlocal_family)))
        for name in (
            b"io_uring_setup",
            b"io_uring_enter",
            b"io_uring_register",
            b"ptrace",
            b"process_vm_readv",
            b"process_vm_writev",
            b"pidfd_getfd",
        ):
            number = seccomp.seccomp_syscall_resolve_name(name)
            if number >= 0:
                checked(seccomp.seccomp_rule_add_array(rule, deny, number, 0, None))
        checked(seccomp.seccomp_load(rule))
    finally:
        seccomp.seccomp_release(rule)


class Beneath(C.Structure):
    _pack_ = 1
    _fields_ = [("allowed_access", C.c_uint64), ("parent_fd", C.c_int32)]


def restrict_files(libc, seccomp, root: Path) -> bool:
    create, add, restrict = (
        seccomp.seccomp_syscall_resolve_name(n)
        for n in (b"landlock_create_ruleset", b"landlock_add_rule", b"landlock_restrict_self")
    )
    if min(create, add, restrict) < 0:
        return False
    abi = libc.syscall(create, None, 0, 1)
    if abi < 0 and C.get_errno() in (errno.ENOSYS, errno.EOPNOTSUPP, errno.EPERM):
        return False
    checked(abi)
    # Landlock v1 handles bits 0..12, v2 adds REFER and v3 adds TRUNCATE.
    handled = (1 << (15 if abi >= 3 else 14 if abi >= 2 else 13)) - 1
    fd = checked(libc.syscall(create, C.byref(C.c_uint64(handled)), C.sizeof(C.c_uint64), 0))
    read, write, execute, list_dir = 1 << 2, 1 << 1, 1, 1 << 3
    read_tree = read | list_dir
    try:

        def allow(path: Path, access: int):
            try:
                opened = os.open(path, os.O_PATH | os.O_CLOEXEC)
            except FileNotFoundError:
                return
            try:
                if not path.is_dir():
                    access &= read | write | execute | (1 << 14)
                checked(libc.syscall(add, fd, 1, C.byref(Beneath(access & handled, opened)), 0))
            finally:
                os.close(opened)

        for directory in ("/usr", "/lib", "/lib64", "/bin", sys.prefix, sys.base_prefix):
            path = Path(directory).resolve()
            if path != Path("/"):
                allow(path, read_tree | execute)
        for directory in ("/etc/fonts", "/sys/devices/system/cpu", "/var/cache/fontconfig"):
            allow(Path(directory), read_tree)
        for file in (
            "/etc/ld.so.cache",
            "/etc/localtime",
            "/etc/os-release",
            "/proc/cpuinfo",
            "/proc/meminfo",
            "/proc/self/maps",
            "/proc/self/status",
            "/dev/urandom",
            "/dev/random",
        ):
            allow(Path(file), read)
        allow(Path("/dev/null"), read | write)
        allow(Path("/dev/zero"), read | write)
        allow(Path(__file__).resolve().parent, read_tree)
        allow(
            Path(os.environ.get("MOTION_LAB_MODEL", "/opt/fitlog/models/pose_landmarker_full.task")), read
        )
        # Input, artifacts, and the private temporary/cache directory. Decoder
        # input never needs execute, device creation or any parent directory.
        writable = read_tree | write | (1 << 4) | (1 << 5) | (1 << 7) | (1 << 8) | (1 << 13) | (1 << 14)
        allow(root, writable)
        checked(libc.syscall(restrict, fd, 0))
    finally:
        os.close(fd)
    return True


def cap(kind: int, value: int) -> None:
    soft, hard = resource.getrlimit(kind)
    candidates = [i for i in (value, soft, hard) if i != resource.RLIM_INFINITY]
    final = min(candidates)
    resource.setrlimit(kind, (final, final))


def apply() -> bool:
    if sys.platform != "linux":
        return False
    os.umask(0o077)
    root = Path(os.environ.get("MOTION_LAB_ROOT", "/var/lib/fitlog/motion")).resolve(strict=True)
    if root == Path("/") or root == Path("/tmp"):
        raise SandboxError("worker_sandbox_unavailable")
    cache = root / ".worker-cache"
    cache.mkdir(mode=0o700, exist_ok=True)
    for key in ("TMPDIR", "XDG_CACHE_HOME", "MPLCONFIGDIR", "HOME"):
        os.environ[key] = str(cache)
    os.environ["OPENBLAS_NUM_THREADS"] = "1"
    os.environ["OMP_NUM_THREADS"] = "2"
    os.sched_setaffinity(0, sorted(os.sched_getaffinity(0))[:4])
    cap(resource.RLIMIT_NOFILE, 256)
    cap(resource.RLIMIT_FSIZE, 512 * 1024**2)
    cap(resource.RLIMIT_AS, 4 * 1024**3)
    cap(resource.RLIMIT_CORE, 0)
    libc = C.CDLL(None, use_errno=True)
    seccomp = C.CDLL("libseccomp.so.2", use_errno=True)
    checked(libc.prctl(38, 1, 0, 0, 0))  # PR_SET_NO_NEW_PRIVS
    deny_network(seccomp)
    return restrict_files(libc, seccomp, root)


def reset_cpu_budget(seconds: int = 360) -> None:
    if sys.platform == "linux":
        # CPU time accumulates over the lifetime of the resident process.
        # Start each analysis with its own deadline while preserving the hard cap.
        usage = resource.getrusage(resource.RUSAGE_SELF)
        budget = math.ceil(usage.ru_utime + usage.ru_stime) + seconds
        _, hard = resource.getrlimit(resource.RLIMIT_CPU)
        resource.setrlimit(
            resource.RLIMIT_CPU, (min(hard, budget) if hard != resource.RLIM_INFINITY else budget, hard)
        )
