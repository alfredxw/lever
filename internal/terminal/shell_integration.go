package terminal

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

const zshWrapperMarker = ".lever-shell-wrapper"

const zshIntegrationScript = `# Lever zero-mutation zsh shell integration (OSC 133 + OSC 7).
if [[ -n "${LEVER_ORIG_ZDOTDIR:-}" && ! -f "${LEVER_ORIG_ZDOTDIR}/.lever-shell-wrapper" ]]; then
  builtin export ZDOTDIR="$LEVER_ORIG_ZDOTDIR"
else
  builtin unset ZDOTDIR
fi
builtin unset LEVER_ORIG_ZDOTDIR

__lever_osc7() {
  builtin emulate -L zsh
  builtin local p="$PWD"
  p="${p//\%/%25}"
  p="${p// /%20}"
  builtin printf '\033]7;file://%s%s\007' "${HOST:-localhost}" "$p"
}

__lever_osc133_precmd() {
  builtin local ec=$?
  builtin emulate -L zsh
  if [[ -n "${__lever_in_cmd:-}" ]]; then
    builtin printf '\033]133;D;%s\007' "$ec"
    builtin unset __lever_in_cmd
  fi
  __lever_osc7
  builtin printf '\033]133;A\007'
  return "$ec"
}

__lever_osc133_preexec() {
  builtin emulate -L zsh
  __lever_in_cmd=1
  builtin printf '\033]133;C\007'
}

__lever_zle_line_init() {
  builtin printf '\033]133;B\007'
  if (( $+widgets[__lever_orig_zle_line_init] )); then
    zle __lever_orig_zle_line_init -- "$@"
  fi
}

__lever_deferred_init() {
  builtin local ec=$?
  builtin emulate -L zsh
  precmd_functions=(${precmd_functions:#__lever_deferred_init})
  (( ${precmd_functions[(Ie)__lever_osc133_precmd]} )) || precmd_functions=(__lever_osc133_precmd $precmd_functions)
  (( ${preexec_functions[(Ie)__lever_osc133_preexec]} )) || preexec_functions=(__lever_osc133_preexec $preexec_functions)
  (( ${chpwd_functions[(Ie)__lever_osc7]} )) || chpwd_functions+=(__lever_osc7)
  if [[ -o zle ]]; then
    if [[ "${widgets[zle-line-init]:-}" == user:* && "${widgets[zle-line-init]}" != user:__lever_zle_line_init ]]; then
      zle -A zle-line-init __lever_orig_zle_line_init 2>/dev/null || true
    fi
    zle -N zle-line-init __lever_zle_line_init 2>/dev/null || true
  fi
  __lever_osc7
  builtin printf '\033]133;A\007'
  return "$ec"
}

{
  builtin typeset _lever_user_zshenv="${ZDOTDIR-$HOME}/.zshenv"
  [[ ! -r "$_lever_user_zshenv" ]] || builtin source -- "$_lever_user_zshenv"
} always {
  builtin unset _lever_user_zshenv
  builtin typeset -ag precmd_functions
  (( ${precmd_functions[(Ie)__lever_deferred_init]} )) || precmd_functions+=(__lever_deferred_init)
}
`

const bashIntegrationScript = `# Lever zero-mutation bash shell integration (OSC 133 + OSC 7).
__lever_init=1
[[ -r /etc/profile ]] && source /etc/profile
if [[ -r "$HOME/.bash_profile" ]]; then
  source "$HOME/.bash_profile"
elif [[ -r "$HOME/.bash_login" ]]; then
  source "$HOME/.bash_login"
elif [[ -r "$HOME/.profile" ]]; then
  source "$HOME/.profile"
elif [[ -r "$HOME/.bashrc" ]]; then
  source "$HOME/.bashrc"
fi
[[ $- == *i* ]] && bind 'set enable-bracketed-paste on' 2>/dev/null

__lever_osc7() {
  local p="$PWD"
  p="${p//\%/%25}"
  p="${p// /%20}"
  printf '\033]7;file://%s%s\007' "${HOSTNAME:-localhost}" "$p"
}

__lever_osc133_precmd() {
  local ec=$?
  __lever_in_prompt=1
  if [[ -n "${__lever_in_cmd:-}" ]]; then
    printf '\033]133;D;%s\007' "$ec"
    unset __lever_in_cmd
  fi
  __lever_osc7
  printf '\033]133;A\007'
  return "$ec"
}

__lever_osc133_epilogue() {
  local ec=$?
  if [[ "$PS1" != *'133;B'* ]]; then
    PS1="${PS1}\[\e]133;B\a\]"
  fi
  unset __lever_in_prompt
  return "$ec"
}

__lever_osc133_preexec() {
  if [[ -n "${__lever_init:-}${__lever_in_prompt:-}" ]]; then
    return 0
  fi
  case "$BASH_COMMAND" in
    __lever_osc133_*|__lever_osc7) return 0 ;;
  esac
  if [[ -z "${__lever_in_cmd:-}" ]]; then
    __lever_in_cmd=1
    printf '\033]133;C\007'
  fi
}

if [[ "$(declare -p PROMPT_COMMAND 2>/dev/null)" == "declare -a"* ]]; then
  PROMPT_COMMAND=(__lever_osc133_precmd "${PROMPT_COMMAND[@]}" __lever_osc133_epilogue)
elif [[ -n "${PROMPT_COMMAND:-}" ]]; then
  PROMPT_COMMAND="__lever_osc133_precmd; ${PROMPT_COMMAND}; __lever_osc133_epilogue"
else
  PROMPT_COMMAND="__lever_osc133_precmd; __lever_osc133_epilogue"
fi

__lever_prev_debug_trap="$(trap -p DEBUG 2>/dev/null | sed -E "s/^trap -- '(.*)' DEBUG$/\1/")"
if [[ -n "$__lever_prev_debug_trap" && "$__lever_prev_debug_trap" != *__lever_osc133_preexec* ]]; then
  trap "__lever_osc133_preexec; ${__lever_prev_debug_trap}" DEBUG
else
  trap '__lever_osc133_preexec' DEBUG
fi
unset __lever_prev_debug_trap
unset __lever_init
`

const fishIntegrationScript = `function __lever_osc7
  set -l p (string replace -a '%' '%25' -- "$PWD" | string replace -a ' ' '%20')
  printf '\033]7;file://%s%s\007' "$hostname" "$p"
end
function __lever_fish_prompt --on-event fish_prompt
  __lever_osc7
  printf '\033]133;A\007\033]133;B\007'
end
function __lever_fish_preexec --on-event fish_preexec
  printf '\033]133;C\007'
end
function __lever_fish_postexec --on-event fish_postexec
  printf '\033]133;D;%s\007' "$status"
end
`

const powershellIntegrationScript = `if ($ExecutionContext.SessionState.LanguageMode -eq "FullLanguage" -and (-not (Test-Path variable:global:__LeverOsc133))) {
  try {
    [Console]::OutputEncoding = [System.Text.UTF8Encoding]::new()
    [Console]::InputEncoding = [System.Text.UTF8Encoding]::new()
    $OutputEncoding = [Console]::OutputEncoding
  } catch {}
  $Global:__LeverOsc133 = @{
    OrigPrompt = $function:prompt
    OrigReadLine = $function:PSConsoleHostReadLine
    HasPrompted = $false
    HasPSReadLine = $null -ne (Get-Module -Name PSReadLine)
    Esc = [char]27
    Bel = [char]7
  }
  function Global:prompt {
    $ec = [int](!$global:?)
    $out = ""
    if ($Global:__LeverOsc133.HasPrompted) {
      $out += "$($Global:__LeverOsc133.Esc)]133;D;$ec$($Global:__LeverOsc133.Bel)"
    }
    $Global:__LeverOsc133.HasPrompted = $true
    try {
      $p = ($ExecutionContext.SessionState.Path.CurrentFileSystemLocation.ProviderPath -replace '\\','/')
      $out += "$($Global:__LeverOsc133.Esc)]7;file:///$p$($Global:__LeverOsc133.Bel)"
    } catch {}
    $out += "$($Global:__LeverOsc133.Esc)]133;A$($Global:__LeverOsc133.Bel)"
    if ($ec -ne 0) { Write-Error "failure" -ea ignore }
    if ($null -ne $Global:__LeverOsc133.OrigPrompt) {
      $out += $Global:__LeverOsc133.OrigPrompt.Invoke()
    }
    $out += "$($Global:__LeverOsc133.Esc)]133;B$($Global:__LeverOsc133.Bel)"
    $out
  }
  if ($Global:__LeverOsc133.HasPSReadLine -and $null -ne $Global:__LeverOsc133.OrigReadLine) {
    function Global:PSConsoleHostReadLine {
      $line = $Global:__LeverOsc133.OrigReadLine.Invoke()
      [Console]::Write("$($Global:__LeverOsc133.Esc)]133;C$($Global:__LeverOsc133.Bel)")
      return $line
    }
  }
}
`

func shellIntegrationEnabled() bool {
	return strings.TrimSpace(os.Getenv("LEVER_SHELL_INTEGRATION")) != "0"
}

func shellWrapperBaseDir(dataDir string) string {
	base := strings.TrimSpace(dataDir)
	if base == "" {
		base = filepath.Join(os.TempDir(), "lever-terminal")
	}
	sum := sha256.Sum256([]byte(zshIntegrationScript + "\x00" + bashIntegrationScript))
	return filepath.Join(base, "shell-wrappers", hex.EncodeToString(sum[:8]))
}

func ensureWrapperFile(path, content string) error {
	if existing, err := os.ReadFile(path); err == nil && string(existing) == content {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".wrap-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func ensureZshWrapperDir(dataDir string) (string, error) {
	dir := filepath.Join(shellWrapperBaseDir(dataDir), "zsh")
	if err := ensureWrapperFile(filepath.Join(dir, zshWrapperMarker), "# Lever managed zsh wrapper\n"); err != nil {
		return "", err
	}
	if err := ensureWrapperFile(filepath.Join(dir, ".zshenv"), zshIntegrationScript); err != nil {
		return "", err
	}
	return dir, nil
}

func ensureBashWrapperFile(dataDir string) (string, error) {
	path := filepath.Join(shellWrapperBaseDir(dataDir), "bash", "rcfile")
	if err := ensureWrapperFile(path, bashIntegrationScript); err != nil {
		return "", err
	}
	return path, nil
}

func encodePowerShellCommand(script string) string {
	u16 := utf16.Encode([]rune(script))
	raw := make([]byte, len(u16)*2)
	for i, code := range u16 {
		raw[i*2] = byte(code)
		raw[i*2+1] = byte(code >> 8)
	}
	return base64.StdEncoding.EncodeToString(raw)
}
