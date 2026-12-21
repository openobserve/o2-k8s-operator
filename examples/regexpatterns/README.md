# Regex pattern examples (OpenObserve Enterprise)

A `RegexPattern` is a redaction pattern; a `StreamPatternAssociation` applies
it to one field of an existing stream.

| File | What it shows |
|------|---------------|
| `redact-card-numbers.yaml` | A card-number pattern redacted in the `message` field of the `default` stream at ingestion |

```bash
kubectl apply -f examples/regexpatterns/
kubectl -n o2operator get regexpatterns.openobserve.ai,streampatternassociations.openobserve.ai
```

Delete the association before the pattern: a pattern still in use waits with
reason `PatternInUse`.
