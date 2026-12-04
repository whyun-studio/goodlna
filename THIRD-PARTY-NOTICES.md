# Third-party notices

GooDLNA itself is licensed under the Apache License 2.0 (see `LICENSE`).

## mpv

The Microsoft Store package of GooDLNA includes `mpv\mpv.exe`, which GooDLNA
starts as a separate program to play videos. mpv is not part of GooDLNA's
source code and is not covered by GooDLNA's license.

- Project: https://mpv.io/
- License: GNU General Public License version 2 or later. See
  `licenses\mpv\LICENSE.GPL` and `licenses\mpv\Copyright`.
- Version: mpv commit `bcde6b93cca4d128d84e1a60d1a6db2cd81c889e`, Windows build
  `mpv-x86_64-20261111-git-bcde6b93cc` from
  https://github.com/shinchiro/mpv-winbuild-cmake/releases/tag/20261111

### Source code

The complete corresponding source code is available from:

- mpv: https://github.com/mpv-player/mpv/tree/bcde6b93cca4d128d84e1a60d1a6db2cd81c889e
- The build scripts and the exact versions of all libraries compiled into this
  `mpv.exe` (FFmpeg, libass, libplacebo and others):
  https://github.com/shinchiro/mpv-winbuild-cmake

If you cannot obtain the source code from these locations, open an issue at
https://github.com/whyun-studio/goodlna/issues and we will provide it, at no
charge beyond the cost of distribution, for at least three years after we last
distributed this version.
