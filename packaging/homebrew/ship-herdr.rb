class ShipHerdr < Formula
  desc "Go terminal workspace manager & TUI frontend powered by herdr-core (hc)"
  homepage "https://github.com/herdrdev/ship-herdr"
  url "https://github.com/herdrdev/ship-herdr/archive/refs/tags/v0.1.0.tar.gz"
  sha256 "REPLACE_WITH_RELEASE_TARBALL_SHA256"
  license "MIT"
  head "https://github.com/herdrdev/ship-herdr.git", branch: "master"

  depends_on "go" => :build

  def install
    build_date = Time.now.utc.strftime("%Y-%m-%d")
    ldflags = %W[
      -s -w
      -X main.version=#{version}
      -X main.commit=#{tap&.user || "homebrew"}
      -X main.buildDate=#{build_date}
    ]

    system "go", "build", *std_go_args(output: bin/"ship", ldflags: ldflags), "./cmd/ship"
    generate_completions_from_executable(bin/"ship", "completion")
  end

  def caveats
    <<~EOS
      ship-herdr requires herdr-core (`hc`) on your PATH to run persistent terminal sessions:
        https://github.com/herdrdev/herdr-core
    EOS
  end

  test do
    assert_match "ship-herdr #{version}", shell_output("#{bin}/ship --version")
    assert_match "_ship_completions", shell_output("#{bin}/ship completion bash")
    assert_match "#compdef ship", shell_output("#{bin}/ship completion zsh")
    assert_match "complete -c ship", shell_output("#{bin}/ship completion fish")
  end
end
