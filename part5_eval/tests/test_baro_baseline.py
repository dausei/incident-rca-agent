import pytest

from rca_eval.contracts import SERVICES, Incident
from rca_eval.runner import run_one, score

pytest.importorskip("baro", reason="B3 needs: pip install fse-baro")
from rca_eval.methods import BaroBaseline  # noqa: E402


def test_runs_on_every_mock_incident(mock_items):
    m = BaroBaseline()
    rows = [score(m, it, *run_one(m, it)) for it in mock_items]
    for r in rows:
        assert r["error"] is None, r["error"]
        resp = r["response"]
        assert sorted(resp["service_ranking"]) == sorted(SERVICES)
        assert resp["fault_type"] is None              # BARO does not name a fault type
        assert r["fault_type_correct"] is None         # so it is left out of fault-type accuracy
        assert resp["details"]["top_series"]


def test_frame_has_series_per_service(mock_items):
    from rca_eval.methods.features import per_second_frame
    it = mock_items[0].incident
    df = per_second_frame(it.telemetry, it.id, it.window, SERVICES)
    assert df["time"].tolist() == list(range(len(df)))
    for s in SERVICES:
        assert {f"{s}_latency", f"{s}_error", f"{s}_cpu", f"{s}_mem"} <= set(df.columns)
    assert not df.isna().any().any()


def test_finds_cpu_and_memory_faults(mock_items):
    # Faults that move one service's own CPU / memory are the easy case for BARO.
    m = BaroBaseline()
    for it in mock_items:
        if it.ground_truth.fault_type in ("cpu_hog", "memory_leak"):
            resp, err = run_one(m, it)
            assert err is None and resp.root_cause_service == it.ground_truth.root_cause_service


def test_no_telemetry_is_an_error():
    from rca_eval.contracts import GroundTruth, LabeledIncident
    it = LabeledIncident(Incident(id="X"), "single", GroundTruth("orders", "crash"))
    resp, err = run_one(BaroBaseline(), it)
    assert resp is None and "no telemetry" in err
