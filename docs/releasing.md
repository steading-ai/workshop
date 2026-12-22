# Releasing Workshop

`main` takes changes only through squash-merged pull requests, so a release's version lands as one, and the tag goes on the merged commit.

1. On a branch from a current `main`, write the next version into `version.go`, and open a pull request with that change alone:

   ```bash
   go tool devtool prepare-release   # --patch for a patch release
   git commit -am "chore(release): vX.Y.Z"
   ```

2. Once it's merged, tag `main` and publish the module to the file proxy ([consuming.md](consuming.md#the-proxy-directory)):

   ```bash
   git switch main && git pull --ff-only --tags
   go tool devtool release-local
   git push origin vX.Y.Z
   ```

`release-local` makes no commit. It refuses a `main` with commits that `origin/main` lacks, a `version.go` that doesn't say the next minor or patch version, and a version that is already tagged or published.
