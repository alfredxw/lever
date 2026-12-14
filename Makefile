.PHONY: web hub-web cloud-web hub hub-image hub-deploy relay relay-image relay-deploy mobile-ios-core mobile-ios mobile-ios-install mobile-ios-simulator mobile-ios-testflight mobile-android-core mobile-android mobile-android-debug mobile-android-test build desktop package dev privacy install-hooks test perf generate
VERSION ?= 0.5.0
ELECTRON_PACK_SCRIPT ?= pack:mac
web:
	pnpm --dir web install --frozen-lockfile
	pnpm --dir web build
build: web
	go build -o bin/lever ./cmd/lever
desktop: web
	rm -rf desktop/resources/bin && mkdir -p desktop/resources/bin
	go build -o desktop/resources/bin/lever ./cmd/lever
	pnpm --dir desktop install --frozen-lockfile
	pnpm --dir desktop build
package: desktop
	pnpm --dir desktop $(ELECTRON_PACK_SCRIPT)
dev:
	go run -tags dev ./cmd/lever --dev-origin http://127.0.0.1:5179
privacy:
	python3 scripts/privacy_check.py
install-hooks:
	bash scripts/hooks/install.sh
test: privacy
	go test -race ./internal/...
	python3 -B -m unittest discover -s internal/plugin/builtin/larkx
	pnpm --dir web build
	pnpm --dir web test:e2e
perf: web
	pnpm --dir web perf:check
generate:
	go run github.com/gzuidhof/tygo@v0.2.21 generate --config internal/model/tygo.yaml


hub-web:
	pnpm --dir web install --frozen-lockfile
	pnpm --dir web exec tsc -b
	pnpm --dir web exec vite build --mode hub
cloud-web:
	pnpm --dir web install --frozen-lockfile
	pnpm --dir web exec tsc -b
	pnpm --dir web exec vite build --mode cloud
hub: hub-web
	go build -trimpath -o bin/lever-hub ./cmd/lever-hub
hub-image: hub-web
	bash deploy/hub/build-image.sh $(VERSION)
hub-deploy:
	mkdir -p output/remote
	COPYFILE_DISABLE=1 tar -czf output/remote/lever-hub-deploy-$(VERSION).tar.gz -C deploy/hub compose.yaml .env.example README.md install.sh systemd
relay:
	go build -trimpath -o bin/lever-relay ./cmd/lever-relay
relay-image:
	bash deploy/relay/build-image.sh $(VERSION)
relay-deploy:
	mkdir -p output/remote
	COPYFILE_DISABLE=1 tar -czf output/remote/lever-relay-deploy-$(VERSION).tar.gz -C deploy/relay compose.yaml .env.example README.md systemd
mobile-ios-core:
	bash mobile/ios/build-core.sh
mobile-ios:
	bash mobile/ios/build-app.sh device
mobile-ios-install:
	bash mobile/ios/build-app.sh install
mobile-ios-simulator:
	bash mobile/ios/build-app.sh simulator
mobile-ios-testflight:
	bash mobile/ios/build-app.sh testflight
mobile-android-core: hub-web
	bash mobile/android/build-core.sh
mobile-android: hub-web
	VERSION=$(VERSION) bash mobile/android/build-app.sh
mobile-android-debug: hub-web
	VERSION=$(VERSION) ANDROID_BUILD_TYPE=debug bash mobile/android/build-app.sh
mobile-android-test:
	cd mobile/android && ./gradlew testDebugUnitTest
