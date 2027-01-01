# Keep this file ASCII: Windows PowerShell 5.1 reads BOM-less files using the local code page.
$ErrorActionPreference = 'Stop'
$oldID = 'cloud.vaala.openvaala.desktop'
$newID = 'cat.vaala.openvaala.desktop'
$currentVersion = 'Software\Microsoft\Windows\CurrentVersion'
$user = [Microsoft.Win32.Registry]::CurrentUser

# 1. Verify the new uninstall entry.
$installDir = $env:OPENVAALA_INSTALL_DIR
$uninstall = $user.OpenSubKey("$currentVersion\Uninstall", $true)
$newUninstall = $uninstall.OpenSubKey($newID)
if (!$newUninstall -or $newUninstall.GetValue('InstallLocation') -ne $installDir -or !$newUninstall.GetValue('UninstallString')) {
    throw 'OpenVaala uninstall entry was not registered.'
}

# 2. Read the startup settings.
$run = $user.OpenSubKey("$currentVersion\Run", $true)
$approved = $user.OpenSubKey("$currentVersion\Explorer\StartupApproved\Run", $true)
if ($approved) {
    $oldApproval = $approved.GetValue($oldID)
    $newApproval = $approved.GetValue($newID)
}

# 3. Register startup. Undo the new entry only if the old Run value remains.
if ($run -and $null -ne $run.GetValue($oldID)) {
    $writeNewCommand = $null -eq $run.GetValue($newID)
    if ($writeNewCommand) {
        if ($approved) {
            if ($null -ne $oldApproval) {
                $approved.SetValue($newID, $oldApproval, [Microsoft.Win32.RegistryValueKind]::Binary)
            } else {
                $approved.DeleteValue($newID, $false)
            }
        }
        $exe = Join-Path $installDir 'OpenVaala.exe'
        $run.SetValue($newID, ('"{0}" --mygo-opened-at-login' -f $exe))
    }
    try {
        $run.DeleteValue($oldID, $false)
    } finally {
        if ($null -ne $run.GetValue($oldID)) {
            if ($writeNewCommand) {
                $run.DeleteValue($newID, $false)
                if ($approved) {
                    if ($null -eq $newApproval) {
                        $approved.DeleteValue($newID, $false)
                    } else {
                        $approved.SetValue($newID, $newApproval, [Microsoft.Win32.RegistryValueKind]::Binary)
                    }
                }
            }
            throw 'Could not remove the old OpenVaala startup command.'
        }
    }
}

# 4. Clean up the old entries. The installer logs failures.
if ($null -ne $oldApproval) {
    $approved.DeleteValue($oldID, $false)
    if ($null -ne $approved.GetValue($oldID)) { throw 'Could not remove the old OpenVaala startup approval.' }
}
$oldUninstall = $uninstall.OpenSubKey($oldID)
if ($oldUninstall -and $oldUninstall.GetValue('InstallLocation') -eq $installDir) {
    $oldUninstall.Close()
    $uninstall.DeleteSubKey($oldID, $false)
}
