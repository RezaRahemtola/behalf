import pytest
from ap2.sdk.constraints import MandateContext
from ap2.sdk.generated.open_payment_mandate import (
    AgentRecurrence,
    AllowedPayees,
    AllowedPaymentInstruments,
    AmountRange,
    Budget,
)
from ap2.sdk.mandate import MandateClient
from ap2.sdk.payment_mandate_chain import PaymentMandateChain
from conftest import AUD, INFERENCE, NAMES, RULES

from behalf_ap2 import mandates


def test_budget_major_reads_back_exactly():
    for minor in [*range(5000), 29, 57, 115, 10**9 + 7]:
        assert int(mandates.budget_major(minor) * 100) == minor


def test_amounts_are_hundredths_of_a_gnot():
    assert mandates.to_minor(100000) == 10
    with pytest.raises(ValueError):
        mandates.to_minor(100001)


def test_open_mandate_mirrors_the_rules(env):
    m = mandates.open_mandate(
        7, RULES + ";min=10000;expires=1900000000;approve_above=500000", env.agent
    )
    by = {type(c): c for c in m.constraints}
    assert by[AmountRange].max == 100 and by[AmountRange].min == 1
    assert by[AmountRange].currency == "GNOT"
    assert int(by[Budget].max * 100) == 200
    assert [p.id for p in by[AllowedPayees].allowed] == [INFERENCE, NAMES]
    assert [(i.id, i.type) for i in by[AllowedPaymentInstruments].allowed] == [
        ("7", "gno.behalf.grant")
    ]
    assert by[AgentRecurrence].max_occurrences == 3
    assert m.exp == 1900000000
    assert m.cnf["jwk"] == env.agent.export_public(as_dict=True)


def test_open_mandate_without_max_caps_at_budget(env):
    m = mandates.open_mandate(1, "budget=50000;payees=", env.agent)
    by = {type(c): c for c in m.constraints}
    assert by[AmountRange].max == 5 and AllowedPayees not in by and AgentRecurrence not in by


def test_sdk_round_trip(env):
    chain = env.chain_for(pid="task-9")
    open_tok, closed = mandates.split_chain(chain)
    assert open_tok == env.open
    payloads = MandateClient().verify(
        token=chain, key_or_provider=lambda _t: env.tap, expected_aud=AUD, expected_nonce="task-9"
    )
    parsed = PaymentMandateChain.parse(payloads)
    assert parsed.closed_mandate.transaction_id == "task-9"
    assert parsed.closed_mandate.payment_amount.amount == 10
    ok = parsed.verify(expected_transaction_id="task-9", mandate_context=MandateContext())
    assert ok == []
    over = parsed.verify(mandate_context=MandateContext(total_amount=195, total_uses=0))
    assert any("budget" in v for v in over)
    assert len(closed.split(".")) > 2


def test_split_chain_wants_two_segments(env):
    with pytest.raises(ValueError):
        mandates.split_chain(env.open)
