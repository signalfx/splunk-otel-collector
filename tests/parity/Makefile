include ../../Makefile.Common

# The goldens were captured from this UF build, so bumping it means regenerating them.
SPLUNK_UF_VERSION ?= 9.4.0
SPLUNK_UF_BUILD_HASH ?= 6b4ebe426ca6
SPLUNK_UF_PASSWORD ?= parityTest123!
export SPLUNK_UF_PASSWORD

UF_ROOT := $(CURDIR)/.local
UF_DIR := $(UF_ROOT)/splunkforwarder-$(SPLUNK_UF_VERSION)-$(SPLUNK_UF_BUILD_HASH)

.PHONY: update-goldens
update-goldens: install-uf
	PARITY_UF_DIR="$(UF_DIR)" $(GOTEST) -update -v -timeout 30m .

.PHONY: install-uf
install-uf:
	@set -eu; \
	if [ -x "$(UF_DIR)/bin/splunk" ]; then exit 0; fi; \
	case "$$(uname -s)/$$(uname -m)" in \
		Linux/x86_64) dir=linux; file=linux-amd64.tgz ;; \
		Linux/aarch64) dir=linux; file=linux-arm64.tgz ;; \
		Darwin/*) dir=osx; file=darwin-universal2.tgz ;; \
		*) echo "no pinned UF tarball for $$(uname -s)/$$(uname -m); set PARITY_UF_DIR to an existing install" >&2; exit 1 ;; \
	esac; \
	url="https://download.splunk.com/products/universalforwarder/releases/$(SPLUNK_UF_VERSION)/$$dir/splunkforwarder-$(SPLUNK_UF_VERSION)-$(SPLUNK_UF_BUILD_HASH)-$$file"; \
	mkdir -p "$(UF_ROOT)"; \
	lock="$(UF_DIR).lock"; \
	if ! mkdir "$$lock"; then echo "UF install is already locked: $$lock" >&2; exit 1; fi; \
	stage=; \
	trap 'if [ -n "$$stage" ]; then rm -rf "$$stage"; fi; rmdir "$$lock"' EXIT; \
	trap 'exit 1' HUP INT TERM; \
	if [ -x "$(UF_DIR)/bin/splunk" ]; then exit 0; fi; \
	if [ -e "$(UF_DIR)" ]; then echo "Incomplete UF installation at $(UF_DIR)" >&2; exit 1; fi; \
	stage=$$(mktemp -d "$(UF_ROOT)/install-uf.XXXXXX"); \
	echo "Downloading $$url"; \
	curl -fsSL -o "$$stage/uf.tgz" "$$url"; \
	tar -xzf "$$stage/uf.tgz" -C "$$stage"; \
	test -x "$$stage/splunkforwarder/bin/splunk"; \
	mkdir -p "$$stage/splunkforwarder/etc/system/local"; \
	(umask 077; printf '[user_info]\nUSERNAME = admin\nPASSWORD = %s\n' "$$SPLUNK_UF_PASSWORD" \
		> "$$stage/splunkforwarder/etc/system/local/user-seed.conf"); \
	mv "$$stage/splunkforwarder" "$(UF_DIR)"
