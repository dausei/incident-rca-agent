"""Single interface every method (agent, B0-B3) implements."""
from __future__ import annotations

from abc import ABC, abstractmethod

from ..contracts import Incident, MethodResponse


class Method(ABC):
    #: Value written to MethodResponse.method and used in the config.
    name: str = "base"

    @abstractmethod
    def diagnose(self, incident: Incident) -> MethodResponse:
        """Return a contract-1 answer. Must not look at ground truth
        (it is not passed in). latency_ms is set by the runner."""
