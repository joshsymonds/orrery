# Embedded, fixed Linux read request. No input paths, environment or code from work.
import hashlib
import json
import os
from pathlib import Path
import shutil
import stat
import subprocess
import sys
import time


def read(path):
    try:
        return Path(path).read_text(encoding="ascii")
    except (OSError, UnicodeError):
        return None


def query(*argv):
    try:
        return subprocess.check_output(argv, stdin=subprocess.DEVNULL,
                                       stderr=subprocess.DEVNULL, text=True)
    except (OSError, UnicodeError, subprocess.CalledProcessError):
        return None


def limits():
    # v2: a leaf's max does not override a parent's ceiling. Refuse hidden
    # ancestry, hybrid mounts and missing/unreadable controller files.
    group = read('/proc/self/cgroup')
    if not group or not group.startswith('0::/') or len(group.splitlines()) != 1:
        return None
    root = Path('/sys/fs/cgroup')
    path = Path(group.rstrip('\n')[4:])
    if path.is_absolute() or '..' in path.parts or not (root / 'cgroup.controllers').exists():
        return None
    # A delegated subtree mounted as / is not evidence of unlimited ancestors.
    if (root / 'cpu.max').exists() or (root / 'memory.max').exists():
        return None
    levels = []
    while path.parts:
        # A dmem controller can further cap device memory. Do not turn
        # an uncorrelated region ceiling into unlimited per-device VRAM.
        dmem = root / path / 'dmem.max'
        if dmem.exists():
            values = read(dmem)
            if values is None or any(not line.endswith(' max') for line in values.splitlines()):
                return None
        levels.append([read(root / path / 'cpu.max'), read(root / path / 'memory.max')])
        path = path.parent
    return levels


def tools():
    found = {}
    for name in ('git', 'go', 'nix', 'cargo', 'rustc', 'cmake', 'clang', 'python3'):
        exe = shutil.which(name)
        if exe:
            try:
                digest = hashlib.sha256()
                with open(exe, 'rb') as binary:
                    for block in iter(lambda: binary.read(65536), b''):
                        digest.update(block)
                found[name] = digest.hexdigest()
            except OSError:
                continue
    return found


result: dict[str, object] = dict(machine=read('/etc/machine-id'), boot=read('/proc/sys/kernel/random/boot_id'),
              observed=time.time_ns(), sample=read('/proc/sys/kernel/random/uuid'))
files = {name: read(name) for name in ('/proc/stat', '/proc/meminfo', '/proc/pressure/cpu',
         '/proc/pressure/memory', '/proc/pressure/io', '/proc/vmstat', '/proc/net/dev', '/proc/net/snmp')}
result['files'] = files
if sys.argv[1] == 'devices':
    files['nvidia-smi'] = query('nvidia-smi', '--query-gpu=uuid,utilization.gpu,memory.total,memory.used',
                                '--format=csv,noheader,nounits')
if sys.argv[1] != 'counters':
    nodes = {}
    for node in Path('/dev/dri').glob('renderD*'):
        try:
            info = node.lstat()
            if stat.S_ISCHR(info.st_mode) and node.resolve() == node:
                nodes[str(node)] = f'{os.major(info.st_rdev)}:{os.minor(info.st_rdev)}'
        except OSError:
            continue
    result['nodes'] = nodes
    result['vulkan'] = query('vulkaninfo')
if sys.argv[1] == 'inventory':
    result.update(arch=os.uname().machine, affinity=len(os.sched_getaffinity(0)),
                  levels=limits(), tools=tools())
print(json.dumps(result))
