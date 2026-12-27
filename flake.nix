{
  description = "ghron development environment";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-25.11";
    git-hooks.url = "github:cachix/git-hooks.nix";
    git-hooks.inputs.nixpkgs.follows = "nixpkgs";
  };

  outputs = { self, nixpkgs, git-hooks, ... }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" "x86_64-darwin" "aarch64-darwin" ];
      forAllSystems = nixpkgs.lib.genAttrs systems;
    in {
      checks = forAllSystems (system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
          modules = (pkgs.buildGoModule {
            pname = "ghron";
            version = "dev";
            src = ./.;
            proxyVendor = true;
            vendorHash = "sha256-3XYsTMeuvx2Q4lzaTm5oxFBSPt0TCU/xBrPqP9McRPk=";
          }).goModules;
          hooks = (import "${git-hooks}/nix" { inherit nixpkgs system; isFlakes = true; }).run {
            src = ./.;
            hooks = {
              gofmt-check = {
                enable = true;
                name = "gofmt check";
                entry = toString (pkgs.writeShellScript "gofmt-check" ''
                  unformatted="$(${pkgs.go}/bin/gofmt -l "$@")" || exit $?
                  if [ -n "$unformatted" ]; then
                    printf 'Run gofmt -w on these files:\n%s\n' "$unformatted"
                    exit 1
                  fi
                '');
                types = [ "go" ];
              };
              go-vet = {
                enable = true;
                name = "go vet";
                entry = "${pkgs.go}/bin/go vet ./...";
                pass_filenames = false;
                always_run = true;
              };
              go-test = {
                enable = true;
                name = "go test";
                entry = "${pkgs.go}/bin/go test ./...";
                pass_filenames = false;
                always_run = true;
              };
            };
          };
        in {
          pre-commit = hooks.overrideAttrs {
            GOPROXY = "file://${modules}";
            GOTOOLCHAIN = "local";
          } // { inherit (hooks) shellHook; };
        });
      devShells = forAllSystems (system:
        let pkgs = nixpkgs.legacyPackages.${system};
        in {
          default = pkgs.mkShell {
            packages = [ pkgs.go ];
            inherit (self.checks.${system}.pre-commit) shellHook;
          };
        });
    };
}
