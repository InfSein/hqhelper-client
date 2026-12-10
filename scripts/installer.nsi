; HqHelper Windows 自定义多语言安装脚本（由 scripts/build.mjs 填充占位符并加上 UTF-8 BOM 后编译）
Unicode true
ManifestDPIAware true
SetCompressor /SOLID lzma

Name "__APP_NAME_PLAIN__" "__APP_NAME_ESC_AMP__"
OutFile "__OUT_FILE__"
; InstallDir 留空以保留命令行 /D=... 覆盖能力，默认安装路径在 .onInit 中动态解析
InstallDir ""
RequestExecutionLevel admin
BrandingText " "

!define MUI_ICON "__APP_ICON__"
!define MUI_UNICON "__APP_ICON__"
!define MUI_ABORTWARNING
!define MUI_FINISHPAGE_RUN
!define MUI_FINISHPAGE_RUN_FUNCTION LaunchAppAsUser
!define MUI_FINISHPAGE_SHOWREADME
!define MUI_FINISHPAGE_SHOWREADME_TEXT "$(MYGO_DESKTOP_SHORTCUT)"
!define MUI_FINISHPAGE_SHOWREADME_FUNCTION CreateDesktopShortcut

!include "MUI2.nsh"

!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

; 多语言界面声明（English 置首作为未匹配系统语言的兜底回退）
!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "SimpChinese"
!insertmacro MUI_LANGUAGE "TradChinese"
!insertmacro MUI_LANGUAGE "Japanese"
!insertmacro MUI_LANGUAGE "Korean"
!insertmacro MUI_LANGUAGE "French"
!insertmacro MUI_LANGUAGE "German"

LangString MYGO_DESKTOP_SHORTCUT ${LANG_ENGLISH} "Create a desktop shortcut"
LangString MYGO_DESKTOP_SHORTCUT ${LANG_SIMPCHINESE} "创建桌面快捷方式"
LangString MYGO_DESKTOP_SHORTCUT ${LANG_TRADCHINESE} "建立桌面捷徑"
LangString MYGO_DESKTOP_SHORTCUT ${LANG_JAPANESE} "デスクトップショートカットを作成"
LangString MYGO_DESKTOP_SHORTCUT ${LANG_KOREAN} "바탕 화면 바로 가기 만들기"
LangString MYGO_DESKTOP_SHORTCUT ${LANG_FRENCH} "Créer un raccourci sur le bureau"
LangString MYGO_DESKTOP_SHORTCUT ${LANG_GERMAN} "Desktopverknüpfung erstellen"

LangString APP_RUNNING_MSG ${LANG_ENGLISH} "__APP_NAME_ESC__ is running. Close it to continue?"
LangString APP_RUNNING_MSG ${LANG_SIMPCHINESE} "__APP_NAME_ESC__ 正在运行，是否立即关闭并继续安装？"
LangString APP_RUNNING_MSG ${LANG_TRADCHINESE} "__APP_NAME_ESC__ 正在執行中，是否立即關閉並繼續安裝？"
LangString APP_RUNNING_MSG ${LANG_JAPANESE} "__APP_NAME_ESC__ が実行中です。終了して続行しますか？"
LangString APP_RUNNING_MSG ${LANG_KOREAN} "__APP_NAME_ESC__이(가) 실행 중입니다. 종료하고 계속하시겠습니까?"
LangString APP_RUNNING_MSG ${LANG_FRENCH} "__APP_NAME_ESC__ est en cours d'exécution. Le fermer pour continuer ?"
LangString APP_RUNNING_MSG ${LANG_GERMAN} "__APP_NAME_ESC__ wird ausgeführt. Zum Fortfahren schließen?"

LangString APP_STILL_RUNNING_MSG ${LANG_ENGLISH} "__APP_NAME_ESC__ is still running. Quit it, then try again."
LangString APP_STILL_RUNNING_MSG ${LANG_SIMPCHINESE} "__APP_NAME_ESC__ 仍在运行，请手动退出后再试。"
LangString APP_STILL_RUNNING_MSG ${LANG_TRADCHINESE} "__APP_NAME_ESC__ 仍在執行中，請手動結束後再試。"
LangString APP_STILL_RUNNING_MSG ${LANG_JAPANESE} "__APP_NAME_ESC__ がまだ終了していません。手動で終了してからやり直してください。"
LangString APP_STILL_RUNNING_MSG ${LANG_KOREAN} "__APP_NAME_ESC__을(를) 종료할 수 없습니다. 수동으로 종료한 후 다시 시도하세요."
LangString APP_STILL_RUNNING_MSG ${LANG_FRENCH} "__APP_NAME_ESC__ est toujours en cours d'exécution. Quittez-le puis réessayez."
LangString APP_STILL_RUNNING_MSG ${LANG_GERMAN} "__APP_NAME_ESC__ wird noch ausgeführt. Beenden Sie das Programm und versuchen Sie es erneut."

; 根据系统 UI 语言校正中文子地区映射，并解析默认/覆盖安装路径
Function .onInit
  SetRegView 64
  SetShellVarContext all

  ; 将新加坡简体、香港/澳门繁体映射至对应的 NSIS 中文语言包
  System::Call 'kernel32::GetUserDefaultUILanguage()i .r0'
  IntCmp $0 0x1004 0 +3 +3
    StrCpy $LANGUAGE ${LANG_SIMPCHINESE}
    Goto lang_done
  IntCmp $0 0x0C04 +2 0 0
  IntCmp $0 0x1404 0 lang_done lang_done
    StrCpy $LANGUAGE ${LANG_TRADCHINESE}
  lang_done:

  ; 若命令行通过 /D=... 显式传入了目录，则保留用户指定路径
  StrCmp $INSTDIR "" 0 instdir_done

  ; 1. 优先检查现有 MyGo 64 位系统级安装路径
  ClearErrors
  ReadRegStr $0 HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\__APP_IDENTIFIER__" "InstallLocation"
  IfErrors +4
  StrCmp $0 "" +3
  Call TrimTrailingBackslash
  IfFileExists "$0\*.*" use_found_dir

  ; 2. 兼容此前安装过的 MyGo 每用户预览版路径
  ClearErrors
  ReadRegStr $0 HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\__APP_IDENTIFIER__" "InstallLocation"
  IfErrors +4
  StrCmp $0 "" +3
  Call TrimTrailingBackslash
  IfFileExists "$0\*.*" use_found_dir

  ; 3. 检查旧版 Electron 系统级安装路径（64 位 HKLM\Software\<GUID>）
  ClearErrors
  ReadRegStr $0 HKLM "Software\__ELECTRON_GUID__" "InstallLocation"
  IfErrors +4
  StrCmp $0 "" +3
  Call TrimTrailingBackslash
  IfFileExists "$0\*.*" use_found_dir

  ; 4. 检查旧版 Electron 每用户安装路径（HKCU\Software\<GUID>）
  ClearErrors
  ReadRegStr $0 HKCU "Software\__ELECTRON_GUID__" "InstallLocation"
  IfErrors +4
  StrCmp $0 "" +3
  Call TrimTrailingBackslash
  IfFileExists "$0\*.*" use_found_dir

  ; 5. 兜底检查 32 位注册表视图中的旧版 Electron 记录
  SetRegView 32
  ClearErrors
  ReadRegStr $0 HKLM "Software\__ELECTRON_GUID__" "InstallLocation"
  SetRegView 64
  IfErrors +4
  StrCmp $0 "" +3
  Call TrimTrailingBackslash
  IfFileExists "$0\*.*" use_found_dir

  ; 6. 全新安装：优先检测是否为固定磁盘的 D:\，否则回退 C:\Program Files\{App Name}
  System::Call 'kernel32::GetDriveTypeW(w "D:\")i .r0'
  StrCmp $0 "3" 0 check_c_drive
  System::Call 'kernel32::GetFileAttributesW(w "D:\")i .r1'
  IntCmp $1 -1 check_c_drive
    StrCpy $INSTDIR "D:\Program Files\__APP_NAME_ESC__"
    Goto instdir_done

  check_c_drive:
  System::Call 'kernel32::GetDriveTypeW(w "C:\")i .r0'
  StrCmp $0 "3" 0 fallback_pf64
  System::Call 'kernel32::GetFileAttributesW(w "C:\")i .r1'
  IntCmp $1 -1 fallback_pf64
    StrCpy $INSTDIR "C:\Program Files\__APP_NAME_ESC__"
    Goto instdir_done

  fallback_pf64:
    StrCpy $INSTDIR "$PROGRAMFILES64\__APP_NAME_ESC__"
    Goto instdir_done

  use_found_dir:
    StrCpy $INSTDIR "$0"

  instdir_done:
FunctionEnd

; 去掉 $0 末尾可能存在的反斜杠
Function TrimTrailingBackslash
  StrCmp $0 "" trim_done
  Push $1
  StrCpy $1 $0 1 -1
  StrCmp $1 "\" 0 +2
    StrCpy $0 $0 -1
  Pop $1
  trim_done:
FunctionEnd

Function un.onInit
  SetRegView 64
  SetShellVarContext all

  System::Call 'kernel32::GetUserDefaultUILanguage()i .r0'
  IntCmp $0 0x1004 0 +3 +3
    StrCpy $LANGUAGE ${LANG_SIMPCHINESE}
    Goto un_lang_done
  IntCmp $0 0x0C04 +2 0 0
  IntCmp $0 0x1404 0 un_lang_done un_lang_done
    StrCpy $LANGUAGE ${LANG_TRADCHINESE}
  un_lang_done:
FunctionEnd

; 退出正在指定安装目录中运行的应用进程
__CLOSE_APP_FUNCTIONS__

Section
  SetRegView 64
  SetShellVarContext all

  Push "$INSTDIR"
  Call CloseApp

  ; 若覆盖旧版 Electron 安装目录，则清理其程序文件残留（不动 %APPDATA%/%LOCALAPPDATA% 用户数据）
  IfFileExists "$INSTDIR\resources\app.asar" clean_electron
  IfFileExists "$INSTDIR\Uninstall __APP_NAME_ESC__.exe" clean_electron clean_electron_done
  clean_electron:
    Delete "$INSTDIR\Uninstall __APP_NAME_ESC__.exe"
    Delete "$INSTDIR\*.dll"
    Delete "$INSTDIR\*.pak"
    Delete "$INSTDIR\*.bin"
    Delete "$INSTDIR\*.dat"
    Delete "$INSTDIR\LICENSE.electron.txt"
    Delete "$INSTDIR\LICENSES.chromium.html"
    RMDir /r "$INSTDIR\resources"
    RMDir /r "$INSTDIR\locales"
    RMDir /r "$INSTDIR\swiftshader"
  clean_electron_done:

  ; 清理旧版本前端静态资源后再写入新文件，避免旧版构建块残留
  RMDir /r "$INSTDIR\dist"
  SetOutPath "$INSTDIR"
__INSTALL_FILES__
  WriteUninstaller "$INSTDIR\Uninstall.exe"

  ; 清理此前旧版每用户 MyGo 安装留下的当前用户快捷方式与卸载注册表项
  SetShellVarContext current
  Delete "$SMPROGRAMS\__SHORTCUT_NAME__.lnk"
  Delete "$DESKTOP\__SHORTCUT_NAME__.lnk"
  SetShellVarContext all
  DeleteRegKey HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\__APP_IDENTIFIER__"

  ; 清理旧版 Electron 注册表记录，避免"应用和功能"出现重复条目
  DeleteRegKey HKLM "Software\__ELECTRON_GUID__"
  DeleteRegKey HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\__ELECTRON_GUID__"
  DeleteRegKey HKCU "Software\__ELECTRON_GUID__"
  DeleteRegKey HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\__ELECTRON_GUID__"
  SetRegView 32
  DeleteRegKey HKLM "Software\__ELECTRON_GUID__"
  DeleteRegKey HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\__ELECTRON_GUID__"
  SetRegView 64

  CreateShortCut "$SMPROGRAMS\__SHORTCUT_NAME__.lnk" "$INSTDIR\__APP_EXE__"

  WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\__APP_IDENTIFIER__" "DisplayName" "__APP_NAME_ESC__"
  WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\__APP_IDENTIFIER__" "DisplayVersion" "__APP_VERSION__"
  WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\__APP_IDENTIFIER__" "DisplayIcon" "$INSTDIR\__APP_EXE__"
__PUBLISHER_REG__
  WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\__APP_IDENTIFIER__" "InstallLocation" "$INSTDIR"
  WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\__APP_IDENTIFIER__" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\__APP_IDENTIFIER__" "QuietUninstallString" '"$INSTDIR\Uninstall.exe" /S'
  WriteRegDWORD HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\__APP_IDENTIFIER__" "NoModify" 1
  WriteRegDWORD HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\__APP_IDENTIFIER__" "NoRepair" 1
  WriteRegDWORD HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\__APP_IDENTIFIER__" "EstimatedSize" __ESTIMATED_SIZE_KB__
SectionEnd

; 通过 explorer.exe 以当前登录用户普通权限启动应用，避免 WebView2 继承管理员权限
Function LaunchAppAsUser
  Exec '"$WINDIR\explorer.exe" "$INSTDIR\__APP_EXE__"'
FunctionEnd

Function CreateDesktopShortcut
  SetShellVarContext all
  SetOutPath "$INSTDIR"
  CreateShortCut "$DESKTOP\__SHORTCUT_NAME__.lnk" "$INSTDIR\__APP_EXE__"
FunctionEnd

Function un.DeleteShortcut
  Exch $0
  Push $1
  StrCpy $1 50
  retry:
    ClearErrors
    Delete $0
    IfErrors 0 done
    IntOp $1 $1 - 1
    IntCmp $1 0 done
    Sleep 100
    Goto retry
  done:
  Pop $1
  Pop $0
FunctionEnd

Section "Uninstall"
  SetRegView 64
  SetShellVarContext all

  Push "$INSTDIR"
  Call un.CloseApp

  Push "$SMPROGRAMS\__SHORTCUT_NAME__.lnk"
  Call un.DeleteShortcut
  Push "$DESKTOP\__SHORTCUT_NAME__.lnk"
  Call un.DeleteShortcut

  DeleteRegKey HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\__APP_IDENTIFIER__"
  DeleteRegKey HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\__APP_IDENTIFIER__"

  RMDir /r "$INSTDIR"
SectionEnd
