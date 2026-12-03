"""AP2 payment mandates for a Behalf grant: the open mandate mirrors the grant
rules; closed mandates are one payment each.

Units: AP2 amounts are integer minor units and the SDK's BudgetEvaluator
assumes 2 decimals, so the pseudo-currency GNOT is declared with 2 decimals:
1 minor unit = 0.01 GNOT = 10 000 ugnot.
"""

import hashlib
import math
import time
import warnings

from ap2.sdk.generated.open_payment_mandate import (
    AgentRecurrence,
    AllowedPayees,
    AllowedPaymentInstruments,
    AmountRange,
    Budget,
    OpenPaymentMandate,
)
from ap2.sdk.generated.payment_mandate import PaymentMandate
from ap2.sdk.generated.types.amount import Amount
from ap2.sdk.generated.types.merchant import Merchant
from ap2.sdk.generated.types.payment_instrument import PaymentInstrument
from ap2.sdk.mandate import MandateClient
from jwcrypto.jwk import JWK

CURRENCY = "GNOT"
UGNOT_PER_MINOR = 10_000
INSTRUMENT_TYPE = "gno.behalf.grant"
# p/policy periods; AP2 has no hourly frequency.
FREQUENCY = {"hour": "ON_DEMAND", "day": "DAILY", "week": "WEEKLY"}


def to_minor(ugnot: int) -> int:
    if ugnot % UGNOT_PER_MINOR:
        raise ValueError(f"{ugnot} ugnot is not a multiple of {UGNOT_PER_MINOR} (0.01 GNOT)")
    return ugnot // UGNOT_PER_MINOR


def budget_major(minor: int) -> float:
    """Budget.max is a float in major units that the SDK reads as
    int(max * 100): the smallest float that reads back as minor."""
    x = minor / 100
    while int(x * 100) < minor:
        x = math.nextafter(x, math.inf)
    return x


def parse_rules(rules: str) -> dict[str, str]:
    """The grant's canonical rules string (GetGrant "rules") as a dict."""
    out = {}
    for entry in rules.split(";"):
        if entry:
            k, _, v = entry.partition("=")
            out[k] = v
    return out


def open_mandate(grant: int, rules: str, agent: JWK, now: int | None = None) -> OpenPaymentMandate:
    """The open mandate mirroring grant's rules. Rules with no AP2 constraint
    (period_budget, approve_above, sub_max, not_before, charge) are enforced
    on chain only."""
    r = parse_rules(rules)
    budget = to_minor(int(r["budget"]))
    cons: list = [
        AmountRange(
            currency=CURRENCY,
            max=to_minor(int(r["max"])) if "max" in r else budget,
            min=to_minor(int(r["min"])) if "min" in r else None,
        ),
        Budget(max=budget_major(budget), currency=CURRENCY),
        AllowedPaymentInstruments(allowed=[PaymentInstrument(id=str(grant), type=INSTRUMENT_TYPE)]),
    ]
    payees = [p for p in r.get("payees", "").split(",") if p]
    if payees:
        cons.append(AllowedPayees(allowed=[Merchant(id=p, name=p) for p in payees]))
    if "recurrence" in r:
        # model_construct: AgentRecurrence(frequency=Frequency.X) breaks
        # MandateClient.create (enum not JSON-serializable) in ap2 v0.2.0.
        cons.append(
            AgentRecurrence.model_construct(
                type="payment.agent_recurrence",
                frequency=FREQUENCY[r.get("period", "day")],
                max_occurrences=int(r["recurrence"]),
            )
        )
    exp = int(r["expires"]) if "expires" in r else None
    return OpenPaymentMandate(
        constraints=cons,
        cnf={"jwk": agent.export_public(as_dict=True)},
        iat=now if now is not None else int(time.time()),
        exp=exp,
    )


def closed_mandate(grant: int, payee: str, amount_ugnot: int, payment_id: str) -> PaymentMandate:
    return PaymentMandate(
        transaction_id=payment_id,
        payee=Merchant(id=payee, name=payee),
        payment_amount=Amount(amount=to_minor(amount_ugnot), currency=CURRENCY),
        payment_instrument=PaymentInstrument(id=str(grant), type=INSTRUMENT_TYPE),
    )


def issue(tap: JWK, mandate: OpenPaymentMandate) -> str:
    """The open mandate SD-JWT signed by the Trusted Agent Provider key."""
    with warnings.catch_warnings():
        # The model_construct'ed AgentRecurrence serializes right but warns.
        warnings.filterwarnings("ignore", "Pydantic serializer warnings", UserWarning)
        return MandateClient().create(payloads=[mandate], issuer_key=tap)


def present(agent: JWK, open_token: str, closed: PaymentMandate, aud: str) -> str:
    """The open~~closed chain; the key-binding nonce is the payment id."""
    return MandateClient().present(
        holder_key=agent,
        mandate_token=open_token,
        payloads=[closed],
        aud=aud,
        nonce=closed.transaction_id,
    )


def sha256_hex(s: str) -> str:
    return hashlib.sha256(s.encode()).hexdigest()


def split_chain(chain: str) -> tuple[str, str]:
    """(open token as issued, closed segment as presented). The chain drops
    the open token's trailing "~"; its hash is over the issued form."""
    segs = chain.split("~~")
    if len(segs) != 2:
        raise ValueError(f"want an open~~closed chain, got {len(segs)} segments")
    open_tok, closed = segs
    if not open_tok.endswith("~"):
        open_tok += "~"
    return open_tok, closed
