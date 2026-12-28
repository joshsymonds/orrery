"""Separate v7 snapshot and v8 checks. These never answer fleet promotion requests."""
from pathlib import Path
import runpy
import time

probe = runpy.run_path(str(Path(__file__).with_name("orrery-probe")))
PASS, FAIL = probe["PASS"], probe["FAIL"]
claim = probe["claim"]


class JointLook(probe["Look"]):
    """One selected node and the controller, before or after a fenced switch."""

    def fact(self, phase, name):
        # The old pair was exercised at the time of the snapshot.
        return super().fact("snapshot" if phase == "baseline" else phase, name)

    def registrations(self, replaced=True):
        # Both nodes must be present in the same controller response.
        now, hosts = self.hosts()
        results = [self.registration_for(node, replaced, now, hosts) for node in (self.controller, self.canary)]
        # Keep the ordinary revision and freshness checks. The controller
        # phase permits a protocol change, so explicitly require the new pair.
        expected = 8 if replaced else 7
        for result in results:
            if result["outcome"] == PASS and result["registration"]["protocol"] != expected:
                result.update(outcome=FAIL, detail=f"expected fleet protocol {expected}")
        return results

    def claims(self):
        after = self.phase != "snapshot"

        def store():
            seen = self.sql(probe["STORE"])
            if seen != self.attempt["store"]:
                return [claim("store", FAIL, "unexpected serving store", store=seen)]
            return [claim("store", PASS, store=seen)]

        out = self.guard("store", store)
        if out[0]["outcome"] != PASS:
            return out
        if self.phase != "follow":
            for host in self.plan["hosts"]:
                out += self.guard(f"package {host}", lambda h=host: [self.package(h)])
            out += self.guard("controller", lambda: self.processes(self.controller, replaced=after))
            if any(c["outcome"] != PASS for c in out):
                return out
            out += self.exchange(replaced=after)
            out += self.guard("receipts", self.receipts)
            out += self.guard("releases", lambda: [self.releases()])
        out += self.guard("commands", lambda: [self.executions()])
        out += self.guard("sessions", lambda: [self.sessions()])
        return out


def check(directory, plan, phase, store, deadline):
    """One isolated record per node. Reconnects reuse IDs and original deadlines."""
    probe["validate"](plan)
    hosts = probe["canaries"](plan)
    if (phase not in ("snapshot", "controller", "follow") or not Path(directory).is_dir()
            or set(plan["hosts"]) != {*hosts, plan["controller"]} or plan["controller"] in hosts):
        raise ValueError("incomplete coordinated plan")
    joint = dict(plan, coordinated=True)
    predecessor = {"snapshot": None, "controller": "snapshot", "follow": "controller"}[phase]
    for host in hosts:
        record = probe["Record"](directory, joint, host)
        with record.lock:
            phases = record.data["phases"]
            # Older passes checked only the worker. Never reuse them or
            # overwrite their command evidence with a fresh attempt.
            registration = f"registration {plan['controller']}"
            for prior in ("snapshot", "controller"):
                for saved in phases.get(prior, []):
                    if saved["verdict"] == PASS and not any(c["name"] == registration for c in saved["claims"]):
                        raise ValueError(f"{host} {prior} lacks {registration} evidence")
            if predecessor and (not phases.get(predecessor) or phases[predecessor][-1]["verdict"] != PASS):
                raise ValueError(f"{host} has no passing {predecessor}")
            if phase == "follow" and phases["controller"][-1]["store"] != store:
                raise ValueError("follow must use the verified serving store")
            rests = {"snapshot": 0} if predecessor else {}
            if phases.get(phase):
                attempt = phases[phase][0]
                if attempt["store"] != store:
                    raise ValueError("operation changed store")
            else:
                attempt = record.begin(phase, plan["operation"], deadline, rests, store=store)
            until = min(deadline, attempt["deadline"])
            while attempt["verdict"] == "unknown" and time.time() < until:
                probe["observe"](JointLook(record, phase, attempt))
                record.save()
                if attempt["verdict"] == "unknown":
                    time.sleep(max(0, min(plan.get("retrySeconds", 2), until - time.time())))
            if attempt["verdict"] != PASS or time.time() >= until:
                raise ValueError(f"{host} did not pass {phase}: {probe['explain'](attempt)}")


def coordinate(executor, plan, directory, deadline):
    """Entry for a standing executor only. There is no local activation fallback.

    reserve must exclusively lock this fresh operation, validate all host
    preparations, permits, predecessors, holds, independent watch and recovery
    executor, and keep the fence until an explicit enable or safe handback.
    """
    pg = runpy.run_path(str(Path(__file__).resolve().parents[3] / "internal/store/postgres/cutover.py"))
    locator = Path(plan["store"] + ".postgres")
    with executor.reserve(plan, deadline) as operation:
        records = directory / "joint"
        records.mkdir(mode=0o700)
        check(records, plan, "snapshot", operation.source_store, deadline)

        def stage():
            operation.fence_and_stop()
            copy = pg["prepare"](locator, operation.source_data, directory / "copy", operation.source_store["system"])
            operation.activate_fenced(copy.target)
            operation.recheck_watch_and_permits()
            target = pg["verify_endpoint"](locator, copy, deadline=deadline)
            if time.time() >= deadline:
                raise TimeoutError("cutover expired before enabling writes")
            operation.record_verified(target)
            return target

        target = pg["handoff"](directory / "writes-possible", stage, operation.enable, operation.handback_if_fenced)
        check(records, plan, "controller", target, deadline)
        operation.follow_originals(records, target)
