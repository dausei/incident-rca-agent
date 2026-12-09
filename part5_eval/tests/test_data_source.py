import pytest

from rca_eval.contracts import FAULT_TYPES
from rca_eval.data_source import load_incidents


def test_loads_daulet_mock(mock_items):
    assert len(mock_items) == 7
    assert {x.ground_truth.fault_type for x in mock_items} == set(FAULT_TYPES)
    for x in mock_items:
        assert x.incident.window["from"] < x.incident.window["to"]


def test_methods_get_telemetry_without_ground_truth(mock_items):
    tel = mock_items[0].incident.telemetry
    assert type(tel).__name__ == "Telemetry"
    assert not hasattr(tel, "get_ground_truth")


def test_split_filter(mock_config):
    cfg = {**mock_config, "data": {**mock_config["data"], "splits": ["cascade"]}}
    items = load_incidents(cfg)
    assert items and all(x.split == "cascade" for x in items)


def test_real_mode_uses_other_dir(mock_config):
    cfg = {**mock_config, "data": {**mock_config["data"], "mode": "real"}}
    with pytest.raises(FileNotFoundError, match="telemetry.duckdb"):
        load_incidents(cfg)


def test_find_telemetry_dir(tmp_path):
    from rca_eval.data_source import find_telemetry_dir
    (tmp_path / "repo" / "telemetry" / "rca_telemetry").mkdir(parents=True)
    (tmp_path / "repo" / "part5").mkdir()
    # part 5 at the repo root, or in a subfolder next to telemetry/
    assert find_telemetry_dir("auto", tmp_path / "repo") == tmp_path / "repo" / "telemetry"
    assert find_telemetry_dir(None, tmp_path / "repo" / "part5") == tmp_path / "repo" / "telemetry"
    with pytest.raises(FileNotFoundError):
        find_telemetry_dir("auto", tmp_path)


def test_ground_truth_has_fault_times(mock_items):
    gt = mock_items[0].ground_truth
    assert gt.fault_start and gt.fault_end and gt.fault_start < gt.fault_end
