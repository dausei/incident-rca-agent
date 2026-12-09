"""B0: uniform random service and fault type."""
from __future__ import annotations

import random

from ..contracts import FAULT_TYPES, SERVICES, Incident, MethodResponse
from .base import Method


class RandomBaseline(Method):
    name = "random"

    def __init__(self, seed: int = 0,
                 services: tuple[str, ...] = SERVICES,
                 fault_types: tuple[str, ...] = FAULT_TYPES) -> None:
        self.seed = seed
        self.services = tuple(services)
        self.fault_types = tuple(fault_types)

    def _rng(self, incident_id: str) -> random.Random:
        # Seeded per incident: same answer for the same incident regardless of
        # order or of which other incidents are in the run.
        return random.Random(f"{self.seed}:{incident_id}")

    def diagnose(self, incident: Incident) -> MethodResponse:
        rng = self._rng(incident.id)
        ranking = list(self.services)
        rng.shuffle(ranking)
        return MethodResponse(
            incident_id=incident.id,
            method=self.name,
            root_cause_service=ranking[0],
            service_ranking=ranking,
            fault_type=rng.choice(self.fault_types),
        )
