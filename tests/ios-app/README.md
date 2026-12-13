# iOS guest acceptance

`python3 tests/ios-app/build.py` uses the installed iPhone SDK on macOS and builds
an ad-hoc signed ARM64 IPA. The application uses UIKit and has no package manager
or third-party dependencies. This signature targets the research guest's install
workflow; it is not an App Store distribution signature.

Install and launch `dev.sinapis.acceptance`. Verify the tap counter, the list of
1,000 rows and the animation tab. The label and device log report observed
CADisplayLink callback FPS and interval P95/P99. The app defaults to 60 Hz.
Select 120 Hz explicitly to request higher rates for the callbacks and animation.
Those callbacks do not measure physical monitor presentation. Record the VM's
display mode, engine revision, host hardware and compositor frame times too.

Additional release IPAs are downloaded outside the checkout:

| Project release | Bundle ID | SHA-256 |
| --- | --- | --- |
| [iSH build 494](https://github.com/ish-app/ish/releases/tag/builds/494) | app.ish.iSH | 74b22a209340c5dc6e94975d8c07e4814ae2299dfe0b62cfa22640090d80f36c |
| [UTM Remote 5.0.9](https://github.com/utmapp/UTM/releases/tag/v5.0.9-2) | com.utmapp.UTM-Remote | 1b0911ebb7675312518c6e592a9d8d478688f893b5d500125ed2d5d434f69c0b |

The iSH hash records the downloaded release bytes. UTM Remote's hash also matches
GitHub's release digest. Both archives passed Sinapis IPA metadata inspection on
2026-12-04; their guest execution is pending the native iOS boot path.

[LINUX DO Community](https://apps.apple.com/us/app/linux-do-community/id6758321192)
is an additional functional target. Apple lookup reports version 1.0.5,
`org.linuxdo.community`, minimum iOS 17.0. Its usable test IPA has not been obtained.
