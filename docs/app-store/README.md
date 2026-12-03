# App Store / TestFlight

What the iOS app (`apps/mobile`, bundle `com.agentping.app`, team `K23SS8W4NZ`) needs for Apple review, and what to
type into App Store Connect.

**Internal** TestFlight testing (people on the App Store Connect team, up to 100) has no review at all: upload a build
and add them. **External** testing (anyone by email or public link) needs Beta App Review once per version, which checks
the same things as App Store review, more lightly.

## What the app has for review

- **Delete account** in Settings (guideline 5.1.1(v)). Calls `delete_account()` (migration
  `20261105000000_delete_account.sql`), which deletes the auth user; everything else cascades.
- **Reviewer sign-in**: `review@agent-ping.com` signs in with a password typed in the code field, and no code is emailed
  (`REVIEW_EMAIL` in `src/app/sign-in.tsx`). Everyone else signs in by emailed code as before.
- **Demo data**: `seed-review-account.sql` gives that account a demo computer and four alerts, and Pro so they're kept
  60 days. Run it again before each submission.
- **Privacy** and **Support** pages: https://agent-ping.com/privacy and https://agent-ping.com/support, linked from
  Settings and the landing page.
- `ITSAppUsesNonExemptEncryption = false` (only HTTPS and the OS's own crypto), so no export-compliance question per build.
- iPhone only (`supportsTablet: false`), so no iPad screenshots.

## One-time setup

1. Push the migration: `npx supabase db push --linked`.
2. Deploy the web pages: `npx wrangler deploy` in `apps/web` (from a checkout whose `public/dl/` is filled).
3. Supabase dashboard → Authentication → Users → Add user: `review@agent-ping.com`, a password, Auto confirm on.
4. Supabase dashboard → SQL editor: run `seed-review-account.sql`.
5. App Store Connect → Apps → + New App: iOS, name "Agent Ping", bundle ID `com.agentping.app`, SKU `agent-ping`.
6. Optional: forward `support@agent-ping.com` somewhere you read (Cloudflare Email Routing). The privacy and support
   pages give that address.

## Build and upload

Local, the same way the dev builds are made (Xcode signs with the team's account):

```bash
cd apps/mobile && npx expo prebuild -p ios --no-install && cd ios && LANG=en_US.UTF-8 pod install
xcodebuild -workspace AgentPing.xcworkspace -scheme AgentPing -configuration Release \
  -destination 'generic/platform=iOS' -archivePath build/AgentPing.xcarchive -allowProvisioningUpdates archive
xcodebuild -exportArchive -archivePath build/AgentPing.xcarchive -exportOptionsPlist ../../../docs/app-store/ExportOptions.plist \
  -exportPath build/export -allowProvisioningUpdates
```

Signing is automatic: Xcode uses a cloud-managed **Apple Distribution** certificate (Apple holds the private key, so
it isn't in the keychain and `security find-identity` won't list it) and the "iOS Team Store Provisioning Profile:
com.agentping.app" (expires 2027-11-04), both made by `-allowProvisioningUpdates`. Checked 2026-11-05: an export
with `destination: export` gave an IPA signed "Apple Distribution: Erickson Talaue (K23SS8W4NZ)" with
`aps-environment: production` and `get-task-allow: false`. Production push needs nothing else: the APNs key in EAS is
token-based and works for both environments.

`pod install` fails with an Encoding::CompatibilityError unless `LANG` is UTF-8. `ExportOptions.plist` has `destination: upload`, so the export uploads to App Store Connect. Each upload needs a higher
build number: set `expo.ios.buildNumber` in `app.json` (then prebuild again) or bump `CFBundleVersion`.

Prefer the local build above (EAS cloud iOS builds cost about $2 each). Or with EAS: `npx eas-cli@latest build -p ios --profile production`, then `npx eas-cli@latest submit -p ios` (asks for
the Apple ID once; build numbers increase on their own).

## App Store listing (API)

`asc.mjs` fills the listing through the App Store Connect API with the team key in
`~/.appstoreconnect/private_keys/` (key `3G3ACL8475`):

```bash
export ASC_ISSUER_ID=9e872249-b543-4986-9376-54bdf6f03321
node docs/app-store/asc.mjs status                      # read only
ASC_REVIEW_PHONE="+1 …" ASC_REVIEW_PASSWORD=… node docs/app-store/asc.mjs metadata
node docs/app-store/asc.mjs screenshots docs/app-store/screenshots/iphone-6.9
```

`metadata` sets the name ("Agent Ping: Session Alerts"; plain "Agent Ping" was taken), subtitle, privacy URL,
categories, age rating, description, keywords, promotional text, URLs, copyright, review contact/demo account/notes,
and attaches the newest processed build. The text is in `LISTING` at the top of the script. Apple won't create the
review details without a contact phone. Filled on 2026-11-06 (version 1.0.0).

`pricing` makes the app free in every territory. `testflight BUILD` fills the test information and sends the build to
Beta App Review (needs the same `ASC_REVIEW_*` variables); `submit BUILD` attaches the build and sends the version to
App Review. The API key can't answer **App Privacy**, so do that on the website first: without it `submit` stops with
`APP_DATA_USAGES_REQUIRED`.

Screenshots are 1320×2868 (6.9", `APP_IPHONE_67`; Apple scales them for smaller iPhones), taken in the iPhone 18
Pro Max Simulator from a **Release** build against local Supabase (a dev build shows Expo's dev tools button), signed
in as a local `review@agent-ping.com` seeded with `seed-review-account.sql`, status bar set with
`xcrun simctl status_bar … override --time 9:41`.

## App Store Connect answers

**TestFlight → Test Information** (needed for external testing)
- Beta App Description: Agent Ping tells you when a Claude Code or Codex session on your computer finishes, needs your
  input, or fails, with a push notification and an alert list on your phone.
- Feedback email: support@agent-ping.com
- Privacy Policy URL: https://agent-ping.com/privacy
- Sign-in required: yes. User name `review@agent-ping.com`, password: the one set in step 3.

**Review notes** (TestFlight and App Store):

> Agent Ping is the phone companion to a command-line tool (`agentping`) that runs on the user's computer and reports
> when an AI coding session (Claude Code, Codex) finishes, needs input, or fails.
>
> To sign in, enter review@agent-ping.com, tap "Email me a code", then enter the password we provided in the field
> shown. Regular users sign in with a 6-digit code sent to their email; this account uses a password so you don't need
> access to its inbox.
>
> The account has a demo computer ("Demo MacBook") with sample alerts. Tap an alert for details; swipe left to
> archive. Settings lists the connected computer and has Delete account. Push notifications arrive when the computer
> sends an alert, which needs the desktop tool, so they can't be triggered from the phone alone.

**App Privacy** (Data types, all "App Functionality", linked to the user, not used for tracking)
- Contact Info → Email Address
- Identifiers → User ID
- User Content → Other User Content (alert text: session titles, project names, summaries, notes)
- Identifiers → Device ID (the push token), if asked

**Other**
- Category: Developer Tools. Age rating: 4+ (no objectionable content).
- Support URL: https://agent-ping.com/support. Marketing URL: https://agent-ping.com

# Google Play

Package `com.agentping.app`. The Play Console app exists (created 2026-11-06, app ID 4974181271667948718) in the
personal developer account "Erickson Talaue": free app,
default language en-US, privacy policy and "no ads" saved, and the store listing pushed from `apps/mobile/store/android`.
EAS holds the upload keystore (Build Credentials `FYoSG3gRmM`); keep Play App Signing on,
so Google holds the app signing key and a lost upload key can be reset.

## Build and upload

Build on the Mac, not on EAS's servers: `--local` runs the same build here with the keystore EAS holds, and costs
nothing (EAS bills about $1 per Android cloud build and $2 per iOS one past the Starter plan's $45 credit; November 2026
went $50 over, almost all Android). It takes about 8 minutes on the Mac Mini.

```bash
cd apps/mobile && export JAVA_HOME=/opt/homebrew/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home ANDROID_HOME=~/Library/Android/sdk
npx eas-cli build -p android --profile production --local --non-interactive --output /tmp/agent-ping.aab
npx eas-cli submit -p android --profile closed --path /tmp/agent-ping.aab
```

That makes a signed `.aab` (versionCode increases on its own, from EAS's remote counter, as with a cloud build), and
`submit --path` uploads that file instead of the latest cloud build. Build releases from a clean worktree of the commit, as with
`cli/release.sh`. The **first** upload has to be by hand in Play Console
(the API can't upload to an app that has no release yet): Test and release → Testing → Internal testing → Create new
release → upload the `.aab` (download it from the EAS build page). After that

```bash
cd apps/mobile && npx eas-cli submit -p android --latest
```

uploads to the internal track as a draft (`submit.production.android` in `eas.json`).

**Service account.** Play access goes through the account-wide service account
`play-publisher@kita-play-publishing.iam.gserviceaccount.com` (shared with kita). Its account permissions cover every
app in the developer account, Agent Ping included: releases to testing and production, store presence, policy
declarations. Its key lives at `~/.config/google-play/service-account.json`; `eas submit` reads it through a gitignored
symlink:

```bash
ln -s ~/.config/google-play/service-account.json apps/mobile/play-service-account.json
```

Change `releaseStatus` to `completed` once the app has been published once; drafts are only allowed before that.

The release has no extra permissions: `android.blockedPermissions` in `app.json` drops SYSTEM_ALERT_WINDOW and the
storage ones that React Native and expo-file-system add, so the Play permission declarations stay empty.

Personal developer accounts made after Nov 2023 need a **closed test with at least 12 testers for 14 days** before
they can apply for production. Organization accounts don't.

## APK on the website (until Play is live)

agent-ping.com/agent-ping.apk comes from the R2 bucket `agent-ping-downloads` through `apps/web/worker.js`: at about 120 MB
it's over the 25 MiB limit for static assets, and it stays out of `public/dl/`, which `cli/release.sh` wipes. To replace it,
without deploying the site:

```bash
cd apps/mobile && npx eas-cli build -p android --profile preview --local --non-interactive --output /tmp/agent-ping.apk
```

(with `JAVA_HOME` and `ANDROID_HOME` set as above; checked 2026-11-30: build 59 came out signed with the same key as the
cloud-built 58).

```bash
cd apps/web && CLOUDFLARE_ACCOUNT_ID=d71c14ff15d909599f3d219aab6586c0 npx wrangler r2 object put agent-ping-downloads/agent-ping.apk --remote --file X.apk --content-type application/vnd.android.package-archive
```

It's signed with the EAS upload key (SHA-256 `83:40:4E:8A…`, added to `.well-known/assetlinks.json` so `/activate` opens
the app). Play installs are signed with Google's key, so someone moving between the APK and Play has to uninstall first.
Never publish a local `android/` Gradle release: those are signed with the public debug key.

## Play Console answers

**App content**
- Privacy policy: https://agent-ping.com/privacy
- App access: some functionality is restricted. Give `review@agent-ping.com`, the password, and the review notes above.
- Ads: no. Target audience: 18+. Content rating questionnaire: Utility / productivity, no to everything.
- Data safety (all collected, not shared, encrypted in transit, users can request deletion via Delete account and
  https://agent-ping.com/support):
  - Personal info → Email address (account management, app functionality)
  - Personal info → User IDs (account management, app functionality)
  - App activity → Other user-generated content (alert text; app functionality)
  - Device or other IDs (the push token; app functionality)
- Account deletion URL: https://agent-ping.com/privacy (it has the steps and what's deleted; Delete account is also in
  Settings). Sign-in type: Username and other authentication. All four data types: not ephemeral, required.
- Content rating contact: support@agent-ping.com. All nine questions No; rated Everyone / PEGI 3.
- Government app: no. Financial features: none. Health: no.

**Store listing** is kept in `apps/mobile/store/android` (title, descriptions, contact details, icon, feature
graphic) and pushed with the same key:

```bash
cd apps/mobile && node scripts/play-store.mjs push store/android --dry-run   # validate, save nothing
cd apps/mobile && node scripts/play-store.mjs push store/android             # save to Play
```

Phone screenshots are in `store/android/images/phoneScreenshots/` (2–8 PNGs). They're 1080×1920 from the `AgentPing`
emulator (`adb shell wm size 1080x1920`, since its own 1080×2400 is taller than Play's 2:1 limit; `wm size reset`
after), a release build against local Supabase signed in as a local `review@agent-ping.com` seeded with
`seed-review-account.sql`, with `adb exec-out screencap -p > shot.png`. A release build refuses plain http, so add
`android:usesCleartextTraffic="true"` to the generated manifest for that build and take it out again. The category
(Tools, set) can't be changed through the API: Play Console → Store settings.

No prices in the listing or the app: Play's payments policy doesn't allow pointing to payment outside Google Play.
