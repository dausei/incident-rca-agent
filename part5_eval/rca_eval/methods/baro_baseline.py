"""B3: BARO (Pham et al., FSE 2024), through the authors' package `fse-baro`.

BARO works on per-second metric series named `<service>_<metric>`:
1. Multivariate Bayesian online change point detection (`bocpd`) on the
   latency and error series finds when the anomaly starts.
2. RobustScorer (`robust_scorer`) scores every series by how far it moves
   after that point, measured in median / IQR units of the part before it,
   and ranks the series.
We turn the ranked series into a ranking of services. BARO does not say what
kind of fault it is, so `fault_type` is left empty (as in the contract).

Install: pip install fse-baro  (MIT, pulls pandas and scikit-learn).
"""
from __future__ import annotations

from ..contracts import SERVICES, Incident, MethodResponse
from .base import Method
from .features import per_second_frame


class BaroBaseline(Method):
    name = "baro"

    def __init__(self, fallback_reference_s: float = 15) -> None:
        # Fail early with a clear message if the package is missing.
        try:
            from baro.anomaly_detection import bocpd  # noqa: F401
            from baro.root_cause_analysis import robust_scorer  # noqa: F401
        except ImportError as e:
            raise ImportError("B3 needs the BARO package: pip install fse-baro") from e
        self.fallback_reference_s = fallback_reference_s

    def diagnose(self, incident: Incident) -> MethodResponse:
        from baro.anomaly_detection import bocpd
        from baro.root_cause_analysis import robust_scorer

        if incident.telemetry is None or incident.window is None:
            raise ValueError(f"{incident.id}: no telemetry, BARO needs metrics")
        data = per_second_frame(incident.telemetry, incident.id, incident.window, SERVICES)

        change_points = [int(p) for p in bocpd(data) if 0 < int(p) < len(data) - 1]
        fallback = not change_points
        if fallback:
            # No change point found: treat the first seconds of the window as normal.
            change_points = [min(int(self.fallback_reference_s), len(data) - 2)]
        ranked_series = robust_scorer(data, anomalies=change_points)["ranks"]

        ranking: list[str] = []
        for col in ranked_series:
            svc = col.split("_", 1)[0]
            if svc in SERVICES and svc not in ranking:
                ranking.append(svc)
        ranking += [s for s in SERVICES if s not in ranking]

        return MethodResponse(
            incident_id=incident.id,
            method=self.name,
            root_cause_service=ranking[0],
            service_ranking=ranking,
            fault_type=None,
            details={
                "change_point_s": change_points[0],
                "fallback": fallback,
                "top_series": ranked_series[:5],
            },
        )
