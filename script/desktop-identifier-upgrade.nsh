!include LogicLib.nsh

!define OPENVAALA_UNINSTALL "Software\Microsoft\Windows\CurrentVersion\Uninstall"
!define OPENVAALA_OLD_UNINSTALL "${OPENVAALA_UNINSTALL}\cloud.vaala.openvaala.desktop"
!define OPENVAALA_NEW_UNINSTALL "${OPENVAALA_UNINSTALL}\cat.vaala.openvaala.desktop"
!define OPENVAALA_UPGRADE_SCRIPT "${__FILEDIR__}/desktop-identifier-upgrade.ps1"

!macro customInit
  ; 1. 在 MyGo 的 OwnFolder 和 CloseApp 之前选择旧安装目录。
  ReadRegStr $0 HKCU "${OPENVAALA_OLD_UNINSTALL}" "InstallLocation"
  ${If} $0 != ""
    ${GetFileName} "$0" $1
    ${If} $1 != "OpenVaala"
      IfSilent unsupportedInstall
      System::Call 'kernel32::GetUserDefaultUILanguage() i .r1'
      IntOp $1 $1 & 0x3ff
      ${If} $1 = 4
        MessageBox MB_OK|MB_ICONSTOP "请先卸载旧版 OpenVaala，再安装新版。对话和设置会保留。"
      ${Else}
        MessageBox MB_OK|MB_ICONSTOP "Uninstall the old version of OpenVaala before installing the new version. Your conversations and settings will be kept."
      ${EndIf}
      unsupportedInstall:
      SetErrorLevel 1
      Quit
    ${EndIf}
    ReadRegStr $1 HKCU "${OPENVAALA_NEW_UNINSTALL}" "InstallLocation"
    ${If} $1 == ""
      StrCpy $INSTDIR $0
    ${EndIf}
  ${EndIf}
!macroend

!macro customInstall
  ; 1. MyGo 写入新卸载项后，迁移旧启动项并清理旧卸载项。
  ReadRegStr $0 HKCU "${OPENVAALA_OLD_UNINSTALL}" "InstallLocation"
  ReadRegStr $1 HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "cloud.vaala.openvaala.desktop"
  ${If} $0 != ""
  ${OrIf} $1 != ""
    InitPluginsDir
    ; 迁移脚本使用纯 ASCII；Windows PowerShell 5.1 按本地代码页读取无 BOM 文件。
    File /oname=$PLUGINSDIR\desktop-identifier-upgrade.ps1 "${OPENVAALA_UPGRADE_SCRIPT}"
    System::Call 'kernel32::SetEnvironmentVariable(t "OPENVAALA_INSTALL_DIR", t "$INSTDIR")'
    nsExec::ExecToStack '"$SYSDIR\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "$PLUGINSDIR\desktop-identifier-upgrade.ps1"'
    Pop $0
    Pop $1
    System::Call 'kernel32::SetEnvironmentVariable(t "OPENVAALA_INSTALL_DIR", p 0)'
    ${If} $0 != "0"
      DetailPrint "OpenVaala identifier migration did not complete ($0); it will be retried on the next installation."
      ClearErrors
      FileOpen $2 "$TEMP\openvaala-identifier-upgrade.log" w
      ${IfNot} ${Errors}
        FileWriteUTF16LE /BOM $2 "OpenVaala identifier migration failed ($0).$\r$\n$1"
        FileClose $2
      ${EndIf}
      ClearErrors
    ${EndIf}
  ${EndIf}
!macroend
