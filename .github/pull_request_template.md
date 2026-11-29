## Summary

<!-- What changed and why? Keep it focused. -->

## Type of change

- [ ] Bug fix
- [ ] New feature
- [ ] Documentation
- [ ] Refactor / internal cleanup
- [ ] Breaking change

## Verification

<!-- Run these locally and paste the relevant result. -->

- [ ] `gofmt -l .` is empty
- [ ] `go vet ./...`
- [ ] `go test ./...`
- [ ] `go test -race ./...`
- [ ] `go build ./...`
- [ ] Added or updated tests for behavior changes
- [ ] Updated README / GoDoc for public API changes

## Reliability and security checklist

- [ ] No API keys, private RPC URLs, or other secrets are included
- [ ] Amount handling still uses integer arithmetic only
- [ ] No address filtering, balance lookup, order, or deposit business logic was added
- [ ] Rate-limit and reorg behavior is documented if changed
- [ ] Callback/cursor semantics are preserved or changes are explained

## Notes for reviewers

<!-- Edge cases, tradeoffs, or follow-ups. -->
