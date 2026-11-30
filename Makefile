ROOT := $(abspath .)
GNO_SRC := $(ROOT)/.cache/gno
GNO := $(ROOT)/.cache/bin/gno
GNODEV := $(ROOT)/.cache/bin/gnodev
GNOKEY := $(ROOT)/.cache/bin/gnokey
EX := $(GNO_SRC)/examples/gno.land
NT_DEPS := avl seqid ufmt uassert urequire testutils cford32 bptree
# gnotif as deployed on onyx: the repo's gno.land/{p,r}/dev paths live under nym-gfanton001 there.
GNOTIF_REV := 72bd76a36a328c27858c80d0630a563ff2b6b3e4
GNOTIF_P := gno/deps/p/nym-gfanton001/gnotif/trigger/v0
GNOTIF_R := gno/deps/r/nym-gfanton001/gnotif/v1

# gno workspace discovery does not follow directory symlinks; deps are copied.
.PHONY: deps test itest tools dev
deps:
	@test -d .cache/gno || git clone --depth 1 --branch v1.8.0 https://github.com/gnolang/gno .cache/gno
	@test -d .cache/gnotif || (git clone -q https://github.com/gfanton/gnotif .cache/gnotif && git -C .cache/gnotif checkout -q $(GNOTIF_REV))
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
	@cp -R $(EX)/r/sys/names gno/deps/r/sys/names
	@test "$$(git -C .cache/gnotif rev-parse HEAD)" = $(GNOTIF_REV) || (echo ".cache/gnotif is not at $(GNOTIF_REV)" >&2; exit 1)
	@mkdir -p $(GNOTIF_P) $(GNOTIF_R)
	@cp .cache/gnotif/gno/p/gnotif/trigger/trigger.gno $(GNOTIF_P)/
	@printf 'module = "gno.land/p/nym-gfanton001/gnotif/trigger/v0"\ngno = "0.9"\n' >$(GNOTIF_P)/gnomod.toml
	@for f in gnotif record render validate; do \
		sed 's#"gno.land/p/dev/gnotif/#"gno.land/p/nym-gfanton001/gnotif/#' .cache/gnotif/gno/r/gnotif/$$f.gno >$(GNOTIF_R)/$$f.gno; done
	@printf 'module = "gno.land/r/nym-gfanton001/gnotif/v1"\ngno = "0.9"\n' >$(GNOTIF_R)/gnomod.toml

test: deps
	cd gno && GNOHOME=$(ROOT)/.cache/gnohome $(GNO) test ./p/... ./r/...

itest: deps
	cd tests/integration && GOTOOLCHAIN=auto go test -count=1 ./...

tools: deps
	@test -x $(GNOKEY) || (cd .cache/gno && GOTOOLCHAIN=auto GOBIN=$(ROOT)/.cache/bin go install ./gno.land/cmd/gnokey)
	@test -x $(GNODEV) || (cd .cache/gno/contribs/gnodev && GOTOOLCHAIN=auto GOBIN=$(ROOT)/.cache/bin go install .)

# gnodev premines every key in -home: scripts/dev-seed.sh keeps its keys in
# another keybase so session keys stay account-less addresses. Without empty
# blocks, a tx after an idle period gets the previous block's time, which
# skews deadline and expiry checks.
dev: tools
	@mkdir -p .cache/gnodev-home
	cd gno && GNOROOT=$(GNO_SRC) $(GNODEV) local -home $(ROOT)/.cache/gnodev-home \
		-chain-id dev -empty-blocks -node-rpc-listener 127.0.0.1:26657 -web-listener 127.0.0.1:8888
