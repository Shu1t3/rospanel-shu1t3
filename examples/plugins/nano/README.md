# Nano (XNO)

This optional example accepts Nano directly into the operator’s wallet. The panel needs no wallet
key. Installing the plugin grants `payments.manage`, which allows it to confirm orders. It requires
a fork build supporting `provides.payment.final_check`. Older hosts reject this manifest.

The selected public RPC node (`rainstorm.city` or `nanoslo.0x.no`) sees the wallet address and
payment queries. The plugin trusts that node’s responses and local timestamps. Use a provider you
trust and reconcile against your wallet. Test with mocks before enabling the payment method.

## Setup

1. Set a panel domain for the hosted payment page.
2. Enter your `nano_…` address, choose a node and set the exchange rate in roubles per XNO.
   The node validates the address checksum. Update the rate manually when needed.
3. Set the invoice lifetime in minutes (5–1440, default 30).
4. Enable Nano in **Settings → Payments**. No callback URL is needed.

## Reconciliation

- The price is rounded up to 0.000001 XNO. A random fractional tag makes each open amount unique.
  The payer must send exactly the displayed amount in one transfer.
- The panel polls the plugin. The payer can also check the status manually. Once the invoice expires,
  the page hides the wallet address, QR code and payment link.
- The plugin checks receivable and received transfers. It accepts a confirmed send block with the
  correct destination and amount from the invoice creation second through ten minutes after expiry.
  A database transaction claims the block for one invoice only.
- Even for a 24-hour invoice, the plugin closes an unpaid invoice only after a successful lookup
  following the ten-minute grace period. RPC failures leave it pending for retry. Check the plugin
  logs after an outage and resume a paused plugin if necessary. Keep the payment method enabled
  while invoices are open.
- Reconcile partial, larger or late payments manually. Check busy wallets manually too. A poll reads
  up to 100 receivable blocks and five history pages of 100 entries each.

## Local checks

```sh
rospanel plugin test .
rospanel plugin pack .
```
