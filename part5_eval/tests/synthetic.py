"""Labels-only incidents (no telemetry) for testing scoring and B0 at scale."""
import random

from rca_eval.contracts import (FAULT_TYPES, SERVICES, SPLITS, UPSTREAM, GroundTruth,
                                Incident, LabeledIncident)


def synthetic_incidents(n, seed=0):
    rng = random.Random(seed)
    out = []
    for i in range(n):
        svc, ft, split = rng.choice(SERVICES), rng.choice(FAULT_TYPES), rng.choice(SPLITS)
        out.append(LabeledIncident(Incident(id=f"SYN-{i:05d}"), split,
                                   GroundTruth(svc, ft, UPSTREAM[svc])))
    return out
