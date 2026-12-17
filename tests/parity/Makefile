include ../../Makefile.Common

# The goldens were captured from this UF build, so bumping it means regenerating them.
SPLUNK_UF_VERSION ?= 9.4.0
SPLUNK_UF_BUILD_HASH ?= 6b4ebe426ca6
SPLUNK_UF_PASSWORD ?= parityTest123!
SPLUNK_UF_SHA512 ?=
unexport SPLUNK_UF_PASSWORD

UF_ROOT := $(CURDIR)/.local
UF_DIR := $(UF_ROOT)/splunkforwarder-$(SPLUNK_UF_VERSION)-$(SPLUNK_UF_BUILD_HASH)

.PHONY: update-goldens
# GNU Make forwards command-line overrides in MAKEFLAGS.
update-goldens: install-uf
	MAKEFLAGS= PARITY_UF_DIR="$(UF_DIR)" $(GOTEST) -update -v -timeout 30m .

.PHONY: install-uf
install-uf: export SPLUNK_UF_PASSWORD := $(SPLUNK_UF_PASSWORD)
install-uf:
	@sh ./install-uf.sh "$(SPLUNK_UF_VERSION)" "$(SPLUNK_UF_BUILD_HASH)" \
		"$(UF_ROOT)" "$(UF_DIR)" "$(SPLUNK_UF_SHA512)"
