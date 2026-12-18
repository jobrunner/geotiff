# Changelog

## [0.2.0](https://github.com/jobrunner/geotiff/compare/v0.1.0...v0.2.0) (2026-12-18)


### Features

* **qa:** accept policy changes approved on the exact head commit ([fc689e6](https://github.com/jobrunner/geotiff/commit/fc689e6d67575f2b203ac3c8de367f929b347a35))
* **qa:** classify changes of the quality baselines ([81008bb](https://github.com/jobrunner/geotiff/commit/81008bb880ffd14062c320360324b3e89d33c29e))
* **qa:** evaluate pull requests against the control surfaces ([7b38d38](https://github.com/jobrunner/geotiff/commit/7b38d38cfaad78c980f80561b3ec2dc587e4a759))
* **qa:** evaluate the origin of required checks ([01bd0bf](https://github.com/jobrunner/geotiff/commit/01bd0bfada27b6ffacdf4f76bec855ea56230410))
* **qa:** select mutation packages from all changed paths ([806b41a](https://github.com/jobrunner/geotiff/commit/806b41a1ee8461f5f2b767885631327ff7b3e2f8))


### Bug Fixes

* **qa:** check the ruleset by its updated_at ([086e581](https://github.com/jobrunner/geotiff/commit/086e581855a3cdcfa67cdc444e644c06d3e6da2f))
* **qa:** compare ruleset list elements by type and value ([80064fb](https://github.com/jobrunner/geotiff/commit/80064fb7020f9a157b749ac59ccdad7e6d10c6e1))
* **qa:** count only the newest pull_request run of a required workflow ([bfc4021](https://github.com/jobrunner/geotiff/commit/bfc40214c1fa3c90279d0a52f3cf3994055d27e1))
* **qa:** detect ruleset changes through its version history ([b5b183a](https://github.com/jobrunner/geotiff/commit/b5b183a6cec9aab8e7fb7ad7ba74d7500776aeef))
* **qa:** flag symlinks and harden the policy evaluator ([6a97519](https://github.com/jobrunner/geotiff/commit/6a97519b5d0a4cfbfabb4e391a0adaf33f891f83))
* **qa:** flag the go.mod ignore directive ([3ff8c0e](https://github.com/jobrunner/geotiff/commit/3ff8c0e83dfcd902f73bd0d80233133bd80e9fe1))
* **qa:** match skip calls with whitespace before the parenthesis ([d96f044](https://github.com/jobrunner/geotiff/commit/d96f044717499a9cba10632974826425edf32ae7))
* **qa:** print the bypass note only with a match ([72abb6a](https://github.com/jobrunner/geotiff/commit/72abb6aac920a817b55754867feaed0dc357de90))
* **qa:** reject trailing data in review input ([93b2070](https://github.com/jobrunner/geotiff/commit/93b20701e937aaee14a5e3f81fc42acd1081835d))
* **qa:** report duplicate ruleset entries as drift ([ced6aca](https://github.com/jobrunner/geotiff/commit/ced6acaebae7d37f5b1d29cc473f30d547b0e49d))
* **qa:** require unchanged neighbours for kept exception markers ([080edb9](https://github.com/jobrunner/geotiff/commit/080edb902e6f9eca743c28fc05c13ccbda8bdfe1))
* **qa:** select consumers of globbed fixture references ([5a38ef6](https://github.com/jobrunner/geotiff/commit/5a38ef6c03ad63f4a86be25325ebc0b69da32ee7))
* **qa:** tighten glob prefixes and document marker limits ([44b2aa1](https://github.com/jobrunner/geotiff/commit/44b2aa13dbbdb736d48de76ad59a7bfc0ac24850))
* **qa:** tighten the policy rules and the drift check ([4275c1f](https://github.com/jobrunner/geotiff/commit/4275c1f679f7b177b9237d3c64df9878e5e590ca))
* **qa:** treat moved exception markers as added ([7f6bbe9](https://github.com/jobrunner/geotiff/commit/7f6bbe93ca1c9f5fe450ff80f7a6b13b5640c2e5))
* **qa:** validate the ruleset history and cross-check updated_at ([1822ffc](https://github.com/jobrunner/geotiff/commit/1822ffc857d99bb19f4d30df0ca81a358548899a))
* **qa:** word the updated_at drift neutrally ([a8c13ce](https://github.com/jobrunner/geotiff/commit/a8c13ce83b2d27a4150c809c296d8ebf8a492503))


### Documentation

* correct and extend the CI policy boundary ([6cf9e6e](https://github.com/jobrunner/geotiff/commit/6cf9e6e2a7c37d56d2f507ddbcc4014815f5a2d7))
* describe the merge gate ([92a89cc](https://github.com/jobrunner/geotiff/commit/92a89cc8c6c5734a921b5d73a23769a1a3601f0f))
* describe the policy boundary of the CI ([7c68290](https://github.com/jobrunner/geotiff/commit/7c682903f6e14802e21049a69b8df27ef61c55b8))
* describe the pull_request origin rule and the re-evaluation ([3356f36](https://github.com/jobrunner/geotiff/commit/3356f36cbafb66a2eebf1ce25cf8d7353eb2f067))
* describe the updated_at check of the ruleset ([ea01aee](https://github.com/jobrunner/geotiff/commit/ea01aee53ad129c2f5a950a0df1f0c236f959c26))
* describe when a push keeps or voids an approval ([0a38bb1](https://github.com/jobrunner/geotiff/commit/0a38bb1ad5358c2475d96d503c65031df33d3009))
* describe when a push keeps or voids an approval ([deadc56](https://github.com/jobrunner/geotiff/commit/deadc56a1afde2343b4048908926be870689d450))
* document the Actions policy and the ruleset version check ([524ee41](https://github.com/jobrunner/geotiff/commit/524ee41bf0442b0e07d264ec20371c6430397d04))
* drop references to the internal plan ([3711543](https://github.com/jobrunner/geotiff/commit/371154321fc1964e7d9d51a846dae5375ceafa3e))
* note fork runs and the review chain fallback for the merge gate ([cf08c3c](https://github.com/jobrunner/geotiff/commit/cf08c3cb878d3301702195c173a0acd65ff9123f))
* record the check that bypass changes set a new updated_at ([8c08434](https://github.com/jobrunner/geotiff/commit/8c08434bf156fe9e3d7f0de96247a87b16763009))
* require an owner check when recording a ruleset version ([a7e17f0](https://github.com/jobrunner/geotiff/commit/a7e17f0d62e7a6c199ce95d9c40f0bfa792c3c3a))
* rewrap the drift sections ([791c516](https://github.com/jobrunner/geotiff/commit/791c516753c20f94d5bda798a9276ac42c0a3b86))

## 0.1.0 (2026-12-01)


### ⚠ BREAKING CHANGES

* WithMaxBlockSize(int) is replaced by WithMaxBlockBytes(int64).
* **deps:** require Go 1.26 and upgrade dependencies with security fixes
* rename Sample to PixelValue and broaden the documentation
* rename module to github.com/jobrunner/geotiff

### Features

* add GeoTIFF reader with point, window and polygon queries ([b466164](https://github.com/jobrunner/geotiff/commit/b4661643648cf40cd293ed96d565ed908ae2340e))
* add geotiffinfo CLI, point server example and README ([e77c998](https://github.com/jobrunner/geotiff/commit/e77c998614d6aa659e66cf04d2b6a317d09b6271))
* **ccitt:** add CCITT RLE, RLEW, Group 3 and Group 4 decoder ([b879bc0](https://github.com/jobrunner/geotiff/commit/b879bc0779e99bbe39a9981097542f5cc393ca92))
* **crs:** add WGS 84 transformations for common projections ([1d9d7ed](https://github.com/jobrunner/geotiff/commit/1d9d7ed3d58468e45b5b4e0e228c8809fbdfe213))
* **examples:** serve map tiles and a Leaflet map in the point server ([516298d](https://github.com/jobrunner/geotiff/commit/516298d27ce389becdaf18d57f58ae0bf295ef3c))
* **lerc:** add pure Go LERC2 decoder ([0ac6c90](https://github.com/jobrunner/geotiff/commit/0ac6c90d9306bbdd5c677a445bb028aab3379377))
* **tile:** add XYZ map tile rendering ([45a6fc1](https://github.com/jobrunner/geotiff/commit/45a6fc12e72907264884587c5a6da578631eaf0d))


### Bug Fixes

* apply prime meridian and angular units from GeoKeys ([523d03a](https://github.com/jobrunner/geotiff/commit/523d03addb2821e47b82855541199dced5fd5a6d))
* batch block rows and tighten codec scratch limits ([1de1d9f](https://github.com/jobrunner/geotiff/commit/1de1d9fb3d8ab64e5e43b1df2dc5a498b17a22c9))
* bound directory reads at Open ([40f73a3](https://github.com/jobrunner/geotiff/commit/40f73a3186a58ea5c0c4bd901e51c304065b8baa))
* bound memory per read operation ([3ed870d](https://github.com/jobrunner/geotiff/commit/3ed870d98f33de52528ce288b378e84640a76867))
* bound SubIFD reads on hostile offset lists ([119f099](https://github.com/jobrunner/geotiff/commit/119f09935c6e137bb2b289ff5533c4fc553f7eb4))
* carry LERC validity masks through to classification ([348fb20](https://github.com/jobrunner/geotiff/commit/348fb20dd5d79d95767c5cb35cd19320c736ab0d))
* **ci:** accept a reports directory with spaces in make ratchet ([b1dc2ba](https://github.com/jobrunner/geotiff/commit/b1dc2ba8f4e806a4559dce11e04e8a665ae379d5))
* **ci:** accept tested packages without statements in the coverage gate ([4bd8881](https://github.com/jobrunner/geotiff/commit/4bd8881eb2294d200e127ab8d023cdbcd6a22b6e))
* **ci:** allow spaces in the paths of the benchmark comparison ([65a51fb](https://github.com/jobrunner/geotiff/commit/65a51fb393ef4e179ecb643de0cb49f990e7bbdf))
* **ci:** close gaps in the benchmark gate found in review ([3054409](https://github.com/jobrunner/geotiff/commit/3054409142aa020598dd0b5e7708bc37ccfdde20))
* **ci:** fail the listed check when go list fails ([9194eab](https://github.com/jobrunner/geotiff/commit/9194eab318afd97d525d0e23520d6af4478b8435))
* **ci:** fail the mutation package lists on a pipeline error ([a1e0bc7](https://github.com/jobrunner/geotiff/commit/a1e0bc7c9872fc91f07738442375c31153c48d50))
* **ci:** harden the mutation ratchet against invalid input ([b66aff1](https://github.com/jobrunner/geotiff/commit/b66aff15d876cc6b1d4086d62e3709285ec3cb00))
* **ci:** ignore removed or added command packages in the API gate ([cccf7de](https://github.com/jobrunner/geotiff/commit/cccf7de236c1d9adb48bf14929485f127cae44d6))
* **ci:** keep the mutation floors when a report holds invalid values ([8d8fa36](https://github.com/jobrunner/geotiff/commit/8d8fa363ba7add5273759ab171e34edf174a467b))
* **ci:** narrow ScanCode exemptions and pin pluggy reliably ([362085c](https://github.com/jobrunner/geotiff/commit/362085ce4a9f4a968fc054c70226e78de5abe52f))
* **ci:** quote the paths of make coverage ([5e6a778](https://github.com/jobrunner/geotiff/commit/5e6a778b553eb81d8b63e665ca0e61e7b5a9917c))
* **ci:** run ScanCode on Python 3.12 and skip SARIF upload for Dependabot ([2a95a86](https://github.com/jobrunner/geotiff/commit/2a95a865ac3971df3cffe5ee159af2a76156b939))
* **ci:** satisfy errcheck and gosec in tools/qa bench ([48ae8dd](https://github.com/jobrunner/geotiff/commit/48ae8dd20d41eeae5cadf8efbc83b96f8f1c2568))
* **ci:** satisfy errcheck and gosec in tools/qa coverage ([fdb3698](https://github.com/jobrunner/geotiff/commit/fdb36984275afdd0397f1ea202a36694946970f4))
* **ci:** satisfy gosec in tools/qa mutation ([9431b28](https://github.com/jobrunner/geotiff/commit/9431b2894d95eafee2c37dbbd464f2193e4851ca))
* **ci:** skip the ratchet job when the full run was skipped ([cc4ba69](https://github.com/jobrunner/geotiff/commit/cc4ba692c53338312ca751dbff4c56d47bab9f97))
* **ci:** stop the API gate on apidiff failures and skip a tag on HEAD ([246ca6f](https://github.com/jobrunner/geotiff/commit/246ca6fef859da03a9ab6db29f22252739df854c))
* **ci:** stop the benchmark gate when a side lists no packages ([0fb0109](https://github.com/jobrunner/geotiff/commit/0fb010927c8a68b3475113ac9b25042af53995f9))
* consistent cancellation and no cache writes after Close ([b583367](https://github.com/jobrunner/geotiff/commit/b583367b4dc4bc2eb7176574448e6d6a2ddf031d))
* count the recoveries Diagnostics does not list ([eaef9e5](https://github.com/jobrunner/geotiff/commit/eaef9e5395f165f1117aca2e47f4c6bada4e80c9))
* **deps:** require Go 1.26 and upgrade dependencies with security fixes ([0dea108](https://github.com/jobrunner/geotiff/commit/0dea108d177e2037c84bd71d0b29951f7a7c3c3b))
* derive grad unit from the CRS code and add the NTF datum ([9752c58](https://github.com/jobrunner/geotiff/commit/9752c586188de3c394fc3ca568386766500bfef9))
* drop platform dependent 64-bit conversions in putSampleFloat64 ([c018b7d](https://github.com/jobrunner/geotiff/commit/c018b7d3917f7abc20b05a244d2b3e35643e31c9))
* evaluate SampleBatch from its prefetched blocks ([4c9fe48](https://github.com/jobrunner/geotiff/commit/4c9fe480bde46c532e41a9f3214f9a8b36d4fb87))
* exact 64-bit nodata and masks for windows beyond the raster ([b43af53](https://github.com/jobrunner/geotiff/commit/b43af53df692cb67b356109e147a73b705fdbb19))
* ignore out-of-file tag values before charging the directory budget ([6f02303](https://github.com/jobrunner/geotiff/commit/6f023037a2aa99e7e955e3247df4b37e056b5379))
* **lerc:** decode lossy floats identically on all platforms ([501bbd3](https://github.com/jobrunner/geotiff/commit/501bbd3fa58fcf04f0756a4c140534087b14f060))
* never decide nodata from the alpha band alone ([aaedfa4](https://github.com/jobrunner/geotiff/commit/aaedfa466920c3385835ecb0965d9981882c7c3d))
* recognise the zstd output cap on amd64 ([f05b84a](https://github.com/jobrunner/geotiff/commit/f05b84ad10043e057c9b9f87afcbfa5894b52b91))
* reject out-of-range values in GeoKey directories and image tags ([b42bc00](https://github.com/jobrunner/geotiff/commit/b42bc0001d73b6c9af99782bce3a5d3907d74c4a))
* report budget overruns as ErrTooLarge ([a8d3cfe](https://github.com/jobrunner/geotiff/commit/a8d3cfe1f3e9924101c9333a39fdaec8909fef9f))
* report budget overruns as ErrTooLarge (lint) ([2b520f8](https://github.com/jobrunner/geotiff/commit/2b520f8db4fe1c5e56fcfd3376903235b6e1144d))
* report JPEG and WebP images smaller than their block ([d98d084](https://github.com/jobrunner/geotiff/commit/d98d08480d3ed21f6ef80e766365ac237c58a400))
* **source:** reject mixed object versions and short range responses ([245e853](https://github.com/jobrunner/geotiff/commit/245e853ab6ccf29b99ef17bfab06d4b7112b228e))
* strict decoding mode and diagnostics for recovered block data ([6663168](https://github.com/jobrunner/geotiff/commit/6663168fd3c5a4561961241f73076ca3b5245842))
* **tile:** choose one longitude branch per tile cell ([dd71965](https://github.com/jobrunner/geotiff/commit/dd71965d4652bec5ff938691e746cf4c290d59ad))
* **tile:** compare 64-bit samples exactly in AutoRamp ([5a20a87](https://github.com/jobrunner/geotiff/commit/5a20a87b8b439596f2f2d87bf002635246539c84))
* **tile:** match point-query classification and report projection errors ([9a2893b](https://github.com/jobrunner/geotiff/commit/9a2893bc0328e717971364d56f34c351dc4fc350))
* use the singular in the Diagnostics overflow entry for one recovery ([83ad48c](https://github.com/jobrunner/geotiff/commit/83ad48c5e80c50ac93ee456c07376b07a2f3e318))
* validate overview and mask IFDs before use ([6951e82](https://github.com/jobrunner/geotiff/commit/6951e82e027f964238b5a501de2a168b38be5dcd))


### Documentation

* describe the quality gates and their baselines ([f20bc1b](https://github.com/jobrunner/geotiff/commit/f20bc1b34fec67cecd365958ec606bdec357a5a3))
* document budget, mask and SubIFD behaviour ([7bf6040](https://github.com/jobrunner/geotiff/commit/7bf60405d217ea41bd05c496ff5e35924d8c675d))
* document pixel classification, window masks and strict decoding ([6f6f581](https://github.com/jobrunner/geotiff/commit/6f6f58168c0ea38d90cac9bb0758d1f639e1bdcf))
* qualify the alpha nodata rule for WithoutMask and tidy wording ([c0f8906](https://github.com/jobrunner/geotiff/commit/c0f8906627fb65aa0429cac3bca9cd5b0a18264a))
* rework documentation for the first public release ([16d9cef](https://github.com/jobrunner/geotiff/commit/16d9cefb8d50f952a653f26eb9e4866e5d10490a))


### Code Refactoring

* rename module to github.com/jobrunner/geotiff ([0f5cd79](https://github.com/jobrunner/geotiff/commit/0f5cd798e3fbeb6fab5279d851500ebfefed1627))
* rename Sample to PixelValue and broaden the documentation ([b15286a](https://github.com/jobrunner/geotiff/commit/b15286ac6e316eb154385fcf1a7e679ed3efc21d))
* rename WithMaxBlockSize to WithMaxBlockBytes(int64) ([74fc716](https://github.com/jobrunner/geotiff/commit/74fc716383ce54b338d43fda35e7d1da6e8b15ba))
