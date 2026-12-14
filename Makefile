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
# tx-indexer v1.5.1 builds against gno v1.8.0-rc.1 (same tx/event encoding as v1.8.0).
TXINDEXER_TAG := v1.5.1
TXINDEXER := $(ROOT)/.cache/bin/tx-indexer
# a2a-tck commit (spec v1.0.1) that bridge/TCK-REPORT.md reports on.
TCK_REV := 5e6f37c2d38eb3d7684686243c34d365c83df49b
# Adena wallet for web-e2e. The Chrome Web Store serves only its latest CRX:
# a store update fails the checksum until these two are bumped.
ADENA_ID := oefglhbffgfkcpboeackfgdagmlnihnh
ADENA_VERSION := 1.23.1
ADENA_SHA256 := de805c55695b61e946a84d277e8cc4ce2255626989245d4253320bb5f1439478
ADENA_DIR := $(ROOT)/.cache/adena
# npm gnotif browser client vendored into behalfd (bridge/internal/web).
GNOTIF_JS := 0.4.0
GNOTIF_JS_INTEGRITY := sha512-cRna3tDY+BaMp4mhh5wZrVntQ83+JO/sQgvNgQs7HIlXVke0Yfw1NtsJULpj7zM9Wi5llG5s2sGazzWbdHL8eg==
GNOTIF_JS_DIR := bridge/internal/web/static/vendor/gnotif-$(GNOTIF_JS)
GNOTIFD := $(ROOT)/.cache/bin/gnotifd
DEV_RPC := 127.0.0.1:26657
DEV_WEB := 127.0.0.1:8888
INDEXER_ADDR := 127.0.0.1:8546
# x402 facilitator (the gnolang/x402 fork's gnofacilitator, pinned by
# bridge/go.mod); approval links point at the demo bridge.
FACILITATOR_ADDR := 127.0.0.1:8402
APPROVAL_ORIGIN := http://127.0.0.1:8090
FACILITATOR := $(ROOT)/.cache/bin/gnofacilitator
GNODEV_FLAGS = local -home $(ROOT)/.cache/gnodev-home -chain-id dev -empty-blocks \
	-node-rpc-listener $(DEV_RPC) -web-listener $(DEV_WEB)
E2E_ENV = BEHALF_E2E=1 BEHALF_RPC=http://$(DEV_RPC) BEHALF_INDEXER_WS=ws://$(INDEXER_ADDR)/graphql/query \
	BEHALF_GNOTIFD=$(GNOTIFD) BEHALF_FACILITATOR=http://$(FACILITATOR_ADDR) BEHALF_APPROVAL_ORIGIN=$(APPROVAL_ORIGIN)

# gno workspace discovery does not follow directory symlinks; deps are copied.
.PHONY: deps test test-mainnet itest tools dev indexer bridge bridge-test facilitator e2e-up e2e-down e2e tck gnotifd gnotif-js-check \
	demo-adk demo-approval demo-e2e clients-test erc8004-fork-test web web-test adena web-e2e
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

# The mainnet build (scripts/deploy.sh NOTIFY_FILES): mainnet has no gnotif.
MAINNET_OMIT := r/behalf/notify.gno r/behalf/notify_test.gno
MAINNET_WS := $(ROOT)/.cache/mainnet-ws
test-mainnet: deps
	@rm -rf $(MAINNET_WS) && mkdir -p $(MAINNET_WS) && cp -R gno/gnowork.toml gno/deps gno/p gno/r $(MAINNET_WS)/
	@cd $(MAINNET_WS) && rm $(MAINNET_OMIT) && ! grep -rl gnotif p r
	cd $(MAINNET_WS) && GNOHOME=$(ROOT)/.cache/gnohome $(GNO) lint ./p/... ./r/... && \
		GNOHOME=$(ROOT)/.cache/gnohome $(GNO) test ./p/... ./r/...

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
	cd gno && GNOROOT=$(GNO_SRC) $(GNODEV) $(GNODEV_FLAGS)

indexer:
	@test -d .cache/tx-indexer || git clone -q --depth 1 --branch $(TXINDEXER_TAG) https://github.com/gnolang/tx-indexer .cache/tx-indexer
	@test "$$(git -C .cache/tx-indexer describe --tags)" = $(TXINDEXER_TAG) || (echo ".cache/tx-indexer is not at $(TXINDEXER_TAG)" >&2; exit 1)
	@test -x $(TXINDEXER) || (cd .cache/tx-indexer && GOTOOLCHAIN=auto go build -o $(TXINDEXER) ./cmd)

# gnotifd at the vendored registry's commit, for the gnotif e2e test (which
# skips without it).
gnotifd: deps
	@test -x $(GNOTIFD) || (cd .cache/gnotif && GOTOOLCHAIN=auto go build -o $(GNOTIFD) ./cmd/gnotifd)

# Checks the vendored gnotif client against the npm tarball's integrity.
GNOTIF_TGZ := .cache/gnotif-npm/gnotif-$(GNOTIF_JS).tgz
GNOTIF_PKG := .cache/gnotif-npm/$(GNOTIF_JS)/package
gnotif-js-check:
	@mkdir -p .cache/gnotif-npm/$(GNOTIF_JS)
	@curl -fsSLo $(GNOTIF_TGZ) https://registry.npmjs.org/gnotif/-/gnotif-$(GNOTIF_JS).tgz
	@test "sha512-$$(openssl dgst -sha512 -binary $(GNOTIF_TGZ) | openssl base64 -A)" = "$(GNOTIF_JS_INTEGRITY)" \
		|| (echo "$(GNOTIF_TGZ): integrity mismatch" >&2; exit 1)
	@tar xzf $(GNOTIF_TGZ) -C .cache/gnotif-npm/$(GNOTIF_JS)
	@cmp $(GNOTIF_PKG)/dist/gnotif.js $(GNOTIF_JS_DIR)/gnotif.js
	@cmp $(GNOTIF_PKG)/dist/sw.js $(GNOTIF_JS_DIR)/sw.js
	@cmp $(GNOTIF_PKG)/LICENSE $(GNOTIF_JS_DIR)/LICENSE
	@echo "vendored gnotif $(GNOTIF_JS) matches the npm tarball"

bridge:
	cd bridge && GOTOOLCHAIN=auto go build -o $(ROOT)/.cache/bin/behalfd ./cmd/behalfd

# Builds web/ into bridge/internal/web/appdist, which behalfd embeds.
web: web/node_modules
	cd web && npm run build

web-test: web/node_modules
	cd web && npm run lint && npm run typecheck && npm test

web/node_modules: web/package.json web/package-lock.json
	cd web && npm ci && touch node_modules

# Unpacks the CRX (a CRX3 header before a zip) into $(ADENA_DIR)/ext;
# Chromium refuses an unpacked extension that keeps _metadata/.
adena:
	@test "$$(cat $(ADENA_DIR)/ext/.version 2>/dev/null)" = $(ADENA_VERSION) || { \
		mkdir -p $(ADENA_DIR) && rm -rf $(ADENA_DIR)/ext && \
		curl -fsSLo $(ADENA_DIR)/adena.crx \
			"https://clients2.google.com/service/update2/crx?response=redirect&prodversion=143.0&acceptformat=crx3&x=id%3D$(ADENA_ID)%26uc" && \
		{ test "$$(shasum -a 256 $(ADENA_DIR)/adena.crx | cut -d' ' -f1)" = $(ADENA_SHA256) || \
			{ echo "adena.crx: sha256 mismatch (store moved past $(ADENA_VERSION)?)" >&2; exit 1; }; } && \
		n=$$(od -An -tu4 -j8 -N4 $(ADENA_DIR)/adena.crx | tr -d ' ') && \
		tail -c +$$((13 + n)) $(ADENA_DIR)/adena.crx >$(ADENA_DIR)/adena.zip && \
		unzip -q $(ADENA_DIR)/adena.zip -d $(ADENA_DIR)/ext && rm -rf $(ADENA_DIR)/ext/_metadata && \
		grep -q '"version": "$(ADENA_VERSION)"' $(ADENA_DIR)/ext/manifest.json && \
		echo $(ADENA_VERSION) >$(ADENA_DIR)/ext/.version && echo "Adena $(ADENA_VERSION) in $(ADENA_DIR)/ext"; }

# Click-through of the web app (web/e2e) with the real Adena extension on a
# fresh stack; headed, so a Chromium window opens. Same trap rule as e2e.
# Not in CI. Screenshots: .cache/webapp-shots.
web-e2e: tools indexer facilitator web adena
	@$(MAKE) -s bridge
	@$(STACK) up || exit $$?; \
	trap '$(ROOT)/scripts/web-e2e.sh down; $(STACK) down' EXIT; trap 'exit 130' INT TERM; \
	$(ROOT)/scripts/web-e2e.sh up && $(ROOT)/scripts/web-e2e.sh test

bridge-test:
	cd bridge && GOTOOLCHAIN=auto go test -count=1 ./...

facilitator:
	cd bridge && GOTOOLCHAIN=auto go build -o $(FACILITATOR) github.com/gnolang/x402/cmd/gnofacilitator

STACK = GNODEV_FLAGS="$(GNODEV_FLAGS)" RPC=$(DEV_RPC) WEB=$(DEV_WEB) INDEXER=$(INDEXER_ADDR) \
	FACILITATOR=$(FACILITATOR_ADDR) APPROVAL_ORIGIN=$(APPROVAL_ORIGIN) $(ROOT)/scripts/e2e-stack.sh

e2e-up: tools indexer facilitator
	$(STACK) up

e2e-down:
	$(STACK) down

# Brings the stack up, runs the e2e tests and takes it down on exit or
# interrupt. The trap is set only once up succeeded: a refused up (stack
# already running) must not tear down someone else's stack.
e2e: tools indexer facilitator
	@$(MAKE) -s gnotifd || echo "gnotifd build failed: the gnotif e2e test will skip" >&2
	@$(STACK) up || exit $$?; \
	trap '$(STACK) down' EXIT; trap 'exit 130' INT TERM; \
	cd bridge && $(E2E_ENV) GOTOOLCHAIN=auto go test -tags e2e -count=1 -v ./e2e/...

# Runs a2a-tck against behalfd's echo agent on a fresh local stack; same
# trap rule as e2e.
tck: tools indexer facilitator bridge
	@$(STACK) up || exit $$?; \
	trap '$(STACK) down' EXIT; trap 'exit 130' INT TERM; \
	TCK_REV=$(TCK_REV) RPC=$(DEV_RPC) INDEXER=$(INDEXER_ADDR) $(ROOT)/scripts/tck.sh

# Demo §5.6 steps 3 and 5 through the stock clients, against a running stack
# (make e2e-up); behalfd keeps running until scripts/demo.sh down.
demo-adk: bridge
	$(ROOT)/scripts/demo.sh adk

demo-approval: bridge
	$(ROOT)/scripts/demo.sh approval

# Fresh stack + behalfd, both demo steps headless, then teardown; same trap
# rule as e2e. Kept out of e2e: it needs uv and, on first run, PyPI.
demo-e2e: tools indexer facilitator bridge
	@$(STACK) up || exit $$?; \
	trap '$(STACK) down' EXIT; trap 'exit 130' INT TERM; \
	$(ROOT)/scripts/demo.sh e2e

clients-test:
	@for d in clients/adk clients/a2a-cli clients/ap2; do \
		(cd $$d && uv run --locked -q ruff format --check . && uv run --locked -q ruff check . && uv run --locked -q pytest -q) || exit 1; done
	node --check clients/x402-pay/pay.mjs

# scripts/erc8004-register.sh against a local anvil fork of Base Sepolia (reads
# the public RPC for fork state, sends only to the fork). Needs foundry and
# network; not in CI.
erc8004-fork-test:
	$(ROOT)/scripts/erc8004-fork-test.sh
