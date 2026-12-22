{
  # quern — `nix run github:akira-toriyama/quern` or `nix develop`.
  #
  # version stays "dev": a build from source has no release number, and the
  # commit comes from the flake's own git rev.
  #
  # vendorHash is null because the module has no dependencies, so there is no
  # go.sum and nothing to vendor.
  description = "Query JSON on standard input with SQL";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-utils.url = "github:numtide/flake-utils";
  };

  outputs = { self, nixpkgs, flake-utils }:
    flake-utils.lib.eachDefaultSystem (system:
      let
        pkgs = import nixpkgs { inherit system; };
        version = "dev";
        rev = self.rev or self.dirtyRev or "unknown";
        v = "github.com/akira-toriyama/quern/internal/version";
      in
      {
        packages.default = pkgs.buildGoModule {
          pname = "quern";
          inherit version;
          src = ./.;
          vendorHash = null;
          ldflags = [
            "-s" "-w"
            "-X ${v}.Version=${version}"
            "-X ${v}.Commit=${rev}"
          ];
          subPackages = [ "cmd/quern" ];
          meta = with pkgs.lib; {
            description = "Query JSON on standard input with SQL";
            homepage = "https://github.com/akira-toriyama/quern";
            license = licenses.mit;
            mainProgram = "quern";
          };
        };

        apps.default = flake-utils.lib.mkApp {
          drv = self.packages.${system}.default;
          name = "quern";
        };

        devShells.default = pkgs.mkShell {
          # pkgs.go, not a pinned go_1_xx: nixpkgs removes EOL versions. go
          # switches up to go.mod's `toolchain` when that is newer.
          packages = [ pkgs.go pkgs.golangci-lint pkgs.govulncheck pkgs.goreleaser ];
        };
      });
}
