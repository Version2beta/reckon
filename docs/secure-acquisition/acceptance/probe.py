"""Exercise the install-free Linux fixture, not the Reckon candidate."""
import json
import socket
import subprocess
import sys


def ip(*args):
    return subprocess.check_output(["ip", *args], text=True).strip()


links = json.loads(ip("-j", "link", "show"))
assert [item["ifname"] for item in links] == ["lo"], links
ip("link", "set", "lo", "up")
public_fixture = "11.231.74.17"
ip("address", "add", f"{public_fixture}/32", "dev", "lo")
assert not ip("-4", "route", "show", "default")
assert not ip("-6", "route", "show", "default")
for other in ("192.168.5.2", "203.0.113.2", "2001:db8::2"):
    # Route lookup only; never send traffic to an off-fixture destination.
    result = subprocess.run(["ip", "route", "get", other], capture_output=True)
    assert result.returncode != 0, (other, result.stdout)


def check_observations(connected, peer, payload):
    if connected != ["admitted"] or peer != public_fixture or payload != b"fixture":
        raise AssertionError("unexpected socket, peer, or response bytes")


child = '''
import socket, sys
for address, port in zip(sys.argv[1::2], sys.argv[2::2]):
    with socket.create_connection((address, int(port)), timeout=2) as conn:
        assert conn.getpeername()[0] == address
        conn.sendall(b"fixture")
'''

with socket.socket() as admitted, socket.socket() as forbidden:
    admitted.bind((public_fixture, 0))
    forbidden.bind(("127.0.0.1", 0))
    for listener in (admitted, forbidden):
        listener.listen()
        listener.settimeout(2)
    spawn = ["setpriv", "--reuid=nobody", "--regid=nogroup", "--clear-groups",
             "--bounding-set=-all", "--inh-caps=-all", "--ambient-caps=-all",
             "--no-new-privs", sys.executable, "-c", child]
    positive = [public_fixture, str(admitted.getsockname()[1])]
    prohibited = ["127.0.0.1", str(forbidden.getsockname()[1])]
    subprocess.run(spawn + positive, check=True, timeout=4)
    with admitted.accept()[0] as conn:
        assert conn.getsockname()[0] == public_fixture
        check_observations(["admitted"], conn.getsockname()[0], conn.makefile("rb").read(7))
    forbidden.setblocking(False)
    try:
        conn, _ = forbidden.accept()
    except BlockingIOError:
        pass
    else:
        conn.close()
        raise AssertionError("unexpected connection in positive control")
    forbidden.settimeout(2)
    subprocess.run(spawn + prohibited, check=True, timeout=4)
    with forbidden.accept()[0] as conn:
        assert conn.makefile("rb").read(7) == b"fixture"
    for observation in ((["admitted"], public_fixture, b"wrong"),
                        (["admitted", "forbidden"], public_fixture, b"fixture")):
        try:
            check_observations(*observation)
        except AssertionError:
            pass
        else:
            raise AssertionError("calibration accepted a deliberately wrong observation")

print("PASS: namespace has only loopback and no routes off fixture; fixture sockets observed both controls; oracle rejected wrong bytes and an extra connection")
