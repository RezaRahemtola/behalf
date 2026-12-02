// Pays a Behalf paid endpoint (behalfd's /pay/<agent>/<task>) with the
// gnolang/x402 fork's auth-capture TypeScript client, signing r/behalf's
// Authorize as a secp256k1 session key from `behalfd session create`.
//
// An answer asking for approval prints the approval link, waits for the
// approver to approve on chain, then pays the same offer again.
//
//   node pay.mjs <url>
//
// Environment:
//   BEHALF_PAYER_KEYFILE    session key file (behalfd session create; mode 0600)
//   BEHALF_GRANT            grant id the payment is drawn from
//   BEHALF_ESCROW           r/behalf package path (the only escrow realm admitted)
//   BEHALF_GNO_RPC          node RPC, e.g. http://127.0.0.1:26657
//   BEHALF_APPROVER_ORIGIN  origin approval links must be at (the bridge)
//   X402_GAS_WANTED         gas of one Authorize (default 25000000)
//   BEHALF_APPROVAL_TIMEOUT seconds to wait for an approval (default 300)
//
// Prints a JSON report on stdout: status, body, settle (PAYMENT-RESPONSE) and
// the approval asked for, if any. Diagnostics go to stderr.
import { readFileSync, statSync } from "node:fs";

import { GnoJSONRPCProvider, GnoWallet } from "@gnolang/gno-js-client";
import { decodePaymentResponseHeader, x402Client, x402HTTPClient } from "@x402/fetch";

import { AuthCaptureGnoScheme } from "@gnolang/x402/auth-capture/client";

function fromEnv(name, fallback) {
  const value = process.env[name];
  if (value === undefined || value === "") {
    if (fallback !== undefined) {
      return fallback;
    }
    throw new Error(`${name} must be set`);
  }
  return value;
}

function readKeyFile(path) {
  if ((statSync(path).mode & 0o077) !== 0) {
    throw new Error(`${path}: readable by others, want mode 0600`);
  }
  return JSON.parse(readFileSync(path, "utf8"));
}

const url = process.argv[2];
if (!url) {
  throw new Error("usage: node pay.mjs <url>");
}
const key = readKeyFile(fromEnv("BEHALF_PAYER_KEYFILE"));
const escrow = fromEnv("BEHALF_ESCROW");
const provider = await GnoJSONRPCProvider.create(fromEnv("BEHALF_GNO_RPC"));
const wallet = await GnoWallet.fromMnemonic(key.mnemonic);
wallet.connect(provider);

const scheme = new AuthCaptureGnoScheme(wallet, {
  grantId: fromEnv("BEHALF_GRANT"),
  escrowRealms: [escrow],
  master: key.master,
  gasWanted: BigInt(fromEnv("X402_GAS_WANTED", "25000000")),
  approverOrigin: fromEnv("BEHALF_APPROVER_ORIGIN"),
});
const client = new x402Client()
  .register("gno:*", scheme)
  .setSpendControls({ allowedAssets: [{ network: "gno:*", asset: "ugnot", maxAmountPerPayment: "1000000" }] });
const http = new x402HTTPClient(client);

console.error(`paying ${url} as session ${key.address} of ${key.master}, grant ${process.env.BEHALF_GRANT}`);
const unpaid = await fetch(url, { method: "POST" });
if (unpaid.status !== 402) {
  throw new Error(`expected 402, got ${unpaid.status}: ${await unpaid.text()}`);
}
const text = await unpaid.text();
const required = http.getPaymentRequiredResponse((h) => unpaid.headers.get(h), text ? JSON.parse(text) : undefined);

// pay signs a fresh Authorize for the offer and sends it.
async function pay() {
  const payload = await client.createPaymentPayload(required);
  return fetch(url, { method: "POST", headers: http.encodePaymentSignatureHeader(payload) });
}

// approved waits until r/behalf shows the approval task approved.
async function approved(task) {
  const deadline = Date.now() + Number(fromEnv("BEHALF_APPROVAL_TIMEOUT", "300")) * 1000;
  for (;;) {
    const out = await provider.evaluateExpression(escrow, `GetTaskStatus(${JSON.stringify(task)})`);
    if (out.includes("TASK_STATE_COMPLETED")) {
      return;
    }
    if (/TASK_STATE_(REJECTED|CANCELED|FAILED)/.test(out)) {
      throw new Error(`approval ${task} was not granted: ${out}`);
    }
    if (Date.now() > deadline) {
      throw new Error(`approval ${task} still pending`);
    }
    await new Promise((r) => setTimeout(r, 1000));
  }
}

let paid = await pay();
const approval = scheme.approvalRequired(paid);
if (approval !== null) {
  console.error(`approval required: ${approval.url ?? approval.task}`);
  console.log(JSON.stringify({ event: "approval-required", task: approval.task, url: approval.url ?? "" }));
  await approved(approval.task);
  console.error("approved; paying the same offer again");
  paid = await pay();
}
const body = await paid.text();
const header = paid.headers.get("PAYMENT-RESPONSE");
const settle = header ? decodePaymentResponseHeader(header) : {};
console.error(`status ${paid.status}${settle.errorReason ? ` reason ${settle.errorReason}` : ""}`);
console.log(JSON.stringify({ status: paid.status, body, settle, approval }));
process.exit(paid.status === 200 ? 0 : 1);
