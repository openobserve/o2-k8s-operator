# Status page domain examples (OpenObserve Enterprise)

A `StatusPageDomain` serves a status page on your own hostname. OpenObserve
proves you own the hostname with a DNS record: a TXT record when the server
runs with `ZO_STATUS_PAGE_DOMAIN_TLS=proxy`, a CNAME with built-in TLS.

| File | What it shows |
|------|---------------|
| `custom-domain.yaml` | A draft page and a claim on `status.example.com` for it |

```bash
kubectl apply -f examples/statuspagedomains/
kubectl -n o2operator get statuspagedomains.openobserve.ai
kubectl -n o2operator get statuspagedomain status-example-com -o jsonpath='{.status.dnsRecord}'
```

## Behaviour

- `Synced` turns true once the claim exists; `Ready` and `Verified` stay
  false with reason `AwaitingDNS`, naming the record, until OpenObserve finds
  it and this organization holds the hostname.
- While the claim is pending or failed the operator asks OpenObserve to verify
  it every 15 minutes, which also keeps it from expiring. Once verified it
  only reads.
- A claim that expires or is removed in the UI, whose page is replaced, or
  whose `Config` moves to another server or organization is claimed again;
  the resource emits a `DomainReclaimed` event, and the record in
  `status.dnsRecord` must be published again.
- `domain`, `statusPageRef` and `statusPageId` cannot change. Deleting the
  resource releases the hostname.
