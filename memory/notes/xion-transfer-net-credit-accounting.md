---
title: Xion transfer balance checks must use net recipient credits
type: gotcha
scope: ["x/xion/keeper/**", "x/globalfee/ante/**", "app/ante*.go"]
confidence: 0.98
sources: [898]
updated: 2026-12-24
---
Xion transfers debit the gross amount but credit recipients only after platform fees; transaction-level affordability checks must account for those credits in message order.
In `x/xion/keeper/msg_server.go`, `Send` sends the fee to the collector before sending the remainder; `MultiSend` subtracts a separately calculated fee from each output.
`getPlatformCoins` computes `ceil(amount * percentage / 10000)` per denom using `math/big`; aggregating outputs before rounding changes recipient balances.
For example, at 100 basis points, outputs of 50,050 and 49,950 credit a shared recipient 98,999, not 99,000.
Review prechecks against handler execution: earlier net receipts can fund later sends, self-sends consume fees rather than the full gross amount, and later receipts cannot fund earlier sends.
