-- Neovim LSP configuration for `nixperf lsp` (LSP 3.17)
-- Requires `nixperf` on PATH.
-- Pass "-target", "iets" or "-target", "both" in `cmd` for iets cost models.

local nixperf_cmd = { "nixperf", "lsp" }
local nixperf_root_markers = { "nixperf.toml", ".nixperf.toml", "flake.nix", ".git" }

-- Neovim 0.11+ native vim.lsp.config API
if vim.lsp and vim.lsp.config then
  vim.lsp.config("nixperf", {
    cmd = nixperf_cmd,
    filetypes = { "nix" },
    root_markers = nixperf_root_markers,
  })
  vim.lsp.enable("nixperf")
  return
end

-- Fallback for Neovim <= 0.10 with nvim-lspconfig
local ok, lspconfig = pcall(require, "lspconfig")
if not ok then
  vim.notify("nixperf: requires Neovim 0.11+ or nvim-lspconfig", vim.log.levels.WARN)
  return
end

local configs = require("lspconfig.configs")
if not configs.nixperf then
  configs.nixperf = {
    default_config = {
      cmd = nixperf_cmd,
      filetypes = { "nix" },
      root_dir = lspconfig.util.root_pattern(unpack(nixperf_root_markers)),
      single_file_support = true,
    },
  }
end

lspconfig.nixperf.setup({})
