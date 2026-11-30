ROOT := $(abspath .)
GNO_SRC := $(ROOT)/.cache/gno
GNO := $(ROOT)/.cache/bin/gno
EX := $(GNO_SRC)/examples/gno.land
NT_DEPS := avl seqid ufmt uassert urequire testutils cford32 bptree

# gno workspace discovery does not follow directory symlinks; deps are copied.
.PHONY: deps test itest
deps:
	@test -d .cache/gno || git clone --depth 1 --branch v1.8.0 https://github.com/gnolang/gno .cache/gno
	@test -x $(GNO) || (cd .cache/gno && GOTOOLCHAIN=auto GOBIN=$(ROOT)/.cache/bin go install ./gnovm/cmd/gno)
	@rm -rf gno/deps && mkdir -p gno/deps/p/nt gno/deps/p/moul gno/deps/p/onbloc gno/deps/r/sys gno/deps/r/gov gno/deps/r/demo gno/deps/p/nt/markdown
	@for p in $(NT_DEPS); do cp -R $(EX)/p/nt/$$p gno/deps/p/nt/$$p; done
	@cp -R $(EX)/p/onbloc/diff gno/deps/p/onbloc/diff
	@cp -R $(EX)/p/moul/addrset gno/deps/p/moul/addrset
	@cp -R $(EX)/r/gov/dao gno/deps/r/gov/dao
	@cp -R $(EX)/p/moul/txlink gno/deps/p/moul/txlink
	@for p in fifo md realmpath; do cp -R $(EX)/p/moul/$$p gno/deps/p/moul/$$p; done
	@cp -R $(EX)/p/nt/mux gno/deps/p/nt/mux
	@cp -R $(EX)/p/nt/markdown/sanitize gno/deps/p/nt/markdown/sanitize
	@cp -R $(EX)/r/demo/profile gno/deps/r/demo/profile
	@cp -R $(EX)/r/sys/users gno/deps/r/sys/users
	@cp -R $(EX)/r/sys/namereg gno/deps/r/sys/namereg

test: deps
	cd gno && GNOHOME=$(ROOT)/.cache/gnohome $(GNO) test ./p/... ./r/...

itest: deps
	cd tests/integration && GOTOOLCHAIN=auto go test -count=1 ./...
