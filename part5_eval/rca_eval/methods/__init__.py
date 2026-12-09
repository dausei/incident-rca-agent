from .base import Method
from .random_baseline import RandomBaseline
from .rule_baseline import RuleBaseline
from .baro_baseline import BaroBaseline
from .llm_baseline import LLMBaseline

# Name in config -> class. The agent is added here later.
REGISTRY: dict[str, type[Method]] = {
    RandomBaseline.name: RandomBaseline,
    RuleBaseline.name: RuleBaseline,
    BaroBaseline.name: BaroBaseline,
    LLMBaseline.name: LLMBaseline,
}

__all__ = ["Method", "RandomBaseline", "RuleBaseline", "BaroBaseline", "LLMBaseline", "REGISTRY"]
