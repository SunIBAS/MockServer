param([Parameter(Mandatory = $true)][string]$Exe)
$full = [IO.Path]::GetFullPath($Exe)
Get-Process -Name mock_server -ErrorAction SilentlyContinue |
  Where-Object { $_.Path -and ($_.Path -ieq $full) } |
  ForEach-Object {
    Write-Host ('  stop PID ' + $_.Id)
    Stop-Process -Id $_.Id -Force
  }
