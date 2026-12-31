"""Move one immutable three-band wl_shm buffer behind the private niri window.

Uses version 1 of wl_compositor, wl_shm and zwlr_layer_shell directly, so the
capture needs only the standard library on the isolated test machine.
"""
import os
import socket
import struct
import sys


def words(*values):
    return struct.pack(f"={len(values)}I", *(v & 0xffffffff for v in values))


def string(value):
    data = value.encode() + b"\0"
    return words(len(data)) + data + bytes(-len(data) % 4)


def send(obj, opcode, *args, fd=None):
    body = b"".join(words(v) if isinstance(v, int) else string(v) for v in args)
    msg = words(obj, (len(body) + 8) << 16 | opcode) + body
    ancillary = [] if fd is None else [(socket.SOL_SOCKET, socket.SCM_RIGHTS, words(fd))]
    if sock.sendmsg([msg], ancillary) != len(msg):
        raise RuntimeError("short Wayland request")


def receive(count):
    data = sock.recv(count, socket.MSG_WAITALL)
    if len(data) != count:
        raise RuntimeError("compositor disconnected")
    return data


def wait_for(obj):
    while True:
        sender, header = struct.unpack("=II", receive(8))
        opcode = header & 0xffff
        data = receive((header >> 16) - 8)
        if sender == 1 and opcode == 0:
            raise RuntimeError("Wayland protocol error")
        if sender == 2 and opcode == 0:
            name, size = struct.unpack_from("=II", data)
            globals_by_name[data[8:7 + size].decode()] = name
        if sender == 8:
            if opcode != 0:
                raise RuntimeError("background layer closed")
            send(8, 6, struct.unpack_from("=I", data)[0])  # ack_configure
        if sender == obj and opcode == 0:
            return


runtime = os.environ["XDG_RUNTIME_DIR"]
if runtime != os.environ["HOME"] or not os.environ["NIRI_SOCKET"].startswith(runtime + "/"):
    raise RuntimeError("private compositor required")
sock = socket.socket(socket.AF_UNIX)
sock.connect(os.path.join(runtime, os.environ["WAYLAND_DISPLAY"]))
globals_by_name = {}
send(1, 1, 2)  # get_registry
send(1, 0, 3)  # sync
wait_for(3)
for index, interface in enumerate(("wl_compositor", "wl_shm", "zwlr_layer_shell_v1"), 4):
    send(2, 0, globals_by_name[interface], interface, 1, index)

width, height = map(int, sys.argv[1:])
send(4, 0, 7)  # create_surface
send(6, 0, 8, 7, 0, 0, "vada-test-bands")  # background, default output
send(8, 0, width * 3, height)
send(8, 1, 5)  # anchor top left
send(8, 2, -1)  # ignore exclusive zones
send(7, 6)  # commit
wait_for(8)
# Keep the two flat controls. A third screen of four-pixel stripes
# exposes the difference between alpha blending and compositor blur.
red, blue = words(0xed2140), words(0x1235ed)
texture = (red * 4 + blue * 4) * ((width + 7) // 8)
row = red * width + blue * width + texture[:4 * width]
with os.fdopen(os.memfd_create("bands"), "wb") as pixels:
    pixels.write(row * height)
    pixels.flush()
    send(5, 0, 9, pixels.tell(), fd=pixels.fileno())
send(9, 0, 10, 0, width * 3, height, len(row), 1)  # XRGB8888
send(7, 1, 10, 0, 0)  # attach once
send(7, 2, 0, 0, width * 3, height)
for callback, line in enumerate(sys.stdin, 11):
    band = int(line)
    send(8, 3, 0, 0, 0, -width * band)  # move layer left by one output
    send(7, 6)
    send(1, 0, callback)
    wait_for(callback)
    print(band, flush=True)
