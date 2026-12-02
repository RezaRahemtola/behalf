import pytest
from google.adk.events import Event
from google.genai import types

import demo

INFER = "gno.land/r/g1x/agents/inference/v0"


def response(state, meta=None, artifacts=None):
    r = {
        "id": "t1",
        "status": {"state": state, "message": {"parts": [{"text": "x"}], "metadata": meta or {}}},
    }
    if artifacts:
        r["artifacts"] = artifacts
    return r


def event(author, resp, text=None):
    content = types.Content(role="model", parts=[types.Part(text=text)]) if text else None
    return Event(author=author, content=content, custom_metadata={"a2a:response": resp})


def test_completed_lookup():
    out = demo.Outcome()
    demo.observe(out, event("names", response("TASK_STATE_WORKING")))
    demo.observe(
        out,
        event(
            "names",
            response("TASK_STATE_COMPLETED", artifacts=[{"parts": [{"text": "test1 -> g1x"}]}]),
            "done",
        ),
    )
    assert (out.agent, out.state, out.artifact_text(), out.texts) == (
        "names",
        "TASK_STATE_COMPLETED",
        "test1 -> g1x",
        ["done"],
    )
    assert out.payment() is None


def test_payment_required():
    accepts = {
        "payTo": INFER,
        "maxAmountRequired": "100000",
        "asset": "ugnot",
        "scheme": "auth-capture",
        "extra": {"func": "Authorize", "escrow": "gno.land/r/g1x/behalf/v0", "paymentId": "t1"},
    }
    meta = {
        demo.X402_STATUS: "payment-required",
        demo.X402_REQUIRED: {"x402Version": 1, "accepts": [accepts]},
    }
    out = demo.Outcome()
    demo.observe(out, event("inference", response("TASK_STATE_INPUT_REQUIRED", meta)))
    assert out.payment() == accepts
    assert demo.report_payment(accepts).startswith(f"payment required: 100000 ugnot to {INFER}")


def test_input_required_without_x402_is_not_payment():
    out = demo.Outcome()
    demo.observe(out, event("inference", response("TASK_STATE_INPUT_REQUIRED")))
    assert out.payment() is None


def test_overall_timeout(monkeypatch, capsys):
    import asyncio

    async def hang(_args):
        await asyncio.sleep(60)
        return 0

    monkeypatch.setattr(demo, "main", hang)
    args = demo.parser().parse_args(["--timeout", "0.05"])
    assert asyncio.run(demo.bounded(args)) == 1
    assert "did not finish within 0.05s" in capsys.readouterr().err


def test_pay_report_is_the_last_json_report():
    out = '{"event": "approval-required", "task": "1.t.1"}\n{"status": 200, "body": "{}"}\n'
    assert demo.pay_report(out) == {"status": 200, "body": "{}"}


def test_pay_report_missing():
    with pytest.raises(ValueError):
        demo.pay_report("not json\n")
