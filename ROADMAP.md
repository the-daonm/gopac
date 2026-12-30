# gopac roadmap

Written 2026-12-30, against v1.6.0 (`f61e60a`). Line numbers and findings refer to that commit.

**How to use this file:** work top to bottom; tick items as they land, and move anything
dropped to "Not planned" with a reason. One item is roughly one commit.

**Versioning:** releases are small, one to three items each, and normally bump only the last
number (v1.6.1 → v1.6.2). The middle number moves only for a major feature. Versions are an
order, not deadlines; if a release grows, split it.

## Direction

gopac is for finding, reviewing and applying package changes safely. When choosing what to do next:

1. Correctness and safety come before features.
2. Every system change stays a visible `pacman` or AUR helper command. gopac does not build packages itself.
3. Never offer partial upgrades.
4. Stay keyboard-first, usable without configuration, and usable in narrow terminals.

Effort: **S** under half a day, **M** one or two days, **L** longer.

---

Bug status: **reproduced** = observed by running it; **from code** = found by reading, reproduce with a test first.

## v1.6.1: wrong data on screen

- [x] **Foreign orphans vanish from the ORPHANS tab when selected** (S, reproduced).
      `GetPackageDetails` rebuilds the package without `IsOrphan`, and the `detailsMsg`
      handler does not restore it. Preserve it in both places, as `IsInstalled` is.
      `internal/manager/search.go`, `internal/ui/models.go`
- [x] **PKGBUILD lookup is wrong for split packages** (S, reproduced).
      `GetPKGBUILD` uses the package name, but AUR git branches are named after `PackageBase`.
      Example: `linux-xanmod-edge-linux-headers-bin-x64v4` returns 404 while its base returns 200.
      Some names return 200 from a branch other than the base, so the user may review the
      wrong file. Read `PackageBase` from the RPC and use it for the URL and cache key.
- [x] **Installed AUR packages show 0 votes** (S, from code). `getAURDetails` does not decode `NumVotes`.

## v1.6.2: PKGBUILD freshness

- [ ] **PKGBUILDs go stale** (S, from code). `InvalidateCaches` skips `pkgbuildCache`, and the
      copy held on each list item survives too. `r` and finished transactions should drop both.
- [ ] **A failed PKGBUILD fetch is never retried** (S, from code). The error text is stored as
      the PKGBUILD content. Carry the error in `pkgbuildMsg`, as `detailsMsg` does.

## v1.6.3: clearer confirm screen and setup

- [ ] **Confirm screen hides packages** (S, from code). Lists over 5 end in "... and N more", and
      queue order is random (map iteration). Show everything in a scrollable, sorted list.
- [ ] **`pacman-contrib` missing from `optdepends`** (S, from code) in both PKGBUILDs, though the README recommends it.
- [ ] **Unknown theme names silently become gruvbox** (S, from code). Warn and list valid names.

## v1.6.4: test foundation (no visible changes)

- [ ] **Make `manager` testable** (M). Put command execution and HTTP behind small interfaces so
      tests need neither pacman nor the network. Coverage now: manager 26.7%, ui 42.9%, main 0%.
- [ ] **Run tests before releasing** (S). `cd.yaml` publishes on a tag without running them.
- [ ] **Add `go vet`, a linter and `go test -race` to CI** (S).

## v1.6.5: safer upgrades

- [ ] **Upgrade confirmation** (S). `U`, and `enter` in UPDATES, start immediately. Show repo and AUR counts first.
- [ ] **Respect `IgnorePkg`** (S). Mark ignored packages in UPDATES, consistently for repo and AUR.
- [ ] **Check `aura` upgrades** (S). `UpdateSystem` runs `<helper> -Syu` for every helper, while
      installs already special-case aura's `-A`. Confirm whether AUR packages get upgraded.

## v1.6.6: removal preview

- [ ] **Removal preview** (M). `-Rns` also removes unneeded dependencies; list them with
      `pacman -Rns --print` on the confirm screen.

## v1.6.7: Arch news

- [ ] **Arch news before upgrading** (M). Show unread items from the archlinux.org RSS feed.
      A failed fetch must warn, not block the upgrade.

## v1.6.8: internal cleanup (no visible changes)

- [ ] **Split `Model.Update`** (M). It is about 520 lines. Extract key, mouse and message handlers with no behaviour change.
- [ ] **Identify packages by source and name** (M). The queue and selection use the name alone, so
      a repo package and an AUR package with the same name collide.
- [ ] **Replace the 500 ms search poll with a debounce** (S). The timer currently runs even when idle.

## v1.7.0: review what changed in AUR updates

- [ ] **PKGBUILD diff for AUR updates** (L). Show what changed since the installed version.
      Start by checking which past revisions the AUR git repository can supply for it.
- [ ] **Review the other build files** (M). Include `.install` scripts and local sources, not just the PKGBUILD.

## v1.7.1: repository names and sorting

- [ ] **Show the real repository** (S). `core`, `extra`, `multilib` and third-party repos all appear
      as "Official" because `parsePacmanOutput` discards the name. Do this before repo filters.
- [ ] **Sort options** (S). Name, votes, installed size, install date.

## v1.7.2: description search

- [ ] **Search descriptions too** (M). Both sources match names only. Make it a toggle and rank name matches first.

## v1.7.3: package details

- [ ] **Package file list** (S). `pacman -Ql` for installed packages.
- [ ] **Open or copy the package URL** (S).

## v1.7.4: dependency navigation

- [ ] **Navigate dependencies** (M). Jump from Depends On / Required By to that package, and back.

## v1.7.5: orphans and cache

- [ ] **Change install reason** (S). `pacman -D --asdeps` / `--asexplicit`; lets users keep a listed orphan.
- [ ] **Clean the package cache** (M). Preview reclaimable space with `paccache -d`, then confirm.

## v1.7.6: config file leftovers

- [ ] **`.pacnew` / `.pacsave` notice** (M). List them after a transaction; leave merging to `pacdiff`.

## v1.7.7: package lists

- [ ] **Export and import package lists** (M). Import goes through the normal queue and confirm screen.

## v1.7.8: downgrade

- [ ] **Downgrade from the local cache** (M). Warn clearly about dependency breakage.

## v1.7.9: packaging

- [ ] **Bash and Zsh completions** (S). Only fish exists today.
- [ ] **aarch64 binary for `gopac-bin`** (S). The source PKGBUILD lists aarch64; the binary one does not.

## v1.8.0: customisation

- [ ] **Custom themes** (M) in the config file.
- [ ] **Configurable keybindings** (L). Generate help and status hints from the same key map.

---

## Not planned

- Building AUR packages without a helper: large security surface, already done well by paru and yay.
- Upgrading selected packages only: partial upgrades are unsupported on Arch.
- Other distributions or Flatpak/Snap: dilutes the focus on pacman and the AUR.

## Suggested next step

Tag v1.6.1 (all items done), then start v1.6.2: PKGBUILD freshness.
