; Installeur de Hub-IA, pour la personne connectée seulement : aucun droit administrateur.
; Appelé par setup/build.sh, qui donne VERSION, ROOT et OUT.
Unicode true
SetCompressor /SOLID lzma
!include MUI2.nsh
!include FileFunc.nsh
!include LogicLib.nsh
!include x64.nsh

!define KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\Hub-IA"

Name "Hub-IA"
OutFile "${OUT}"
RequestExecutionLevel user
InstallDir "$LOCALAPPDATA\Programs\Hub-IA"
InstallDirRegKey HKCU "${KEY}" "InstallLocation"
ShowInstDetails nevershow
ShowUninstDetails nevershow
VIProductVersion "${VERSION}.0"
VIAddVersionKey /LANG=1036 "ProductName" "Hub-IA"
VIAddVersionKey /LANG=1036 "FileDescription" "Installation de Hub-IA"
VIAddVersionKey /LANG=1036 "FileVersion" "${VERSION}"
VIAddVersionKey /LANG=1036 "ProductVersion" "${VERSION}"
VIAddVersionKey /LANG=1036 "LegalCopyright" "Hub-IA"

!define MUI_ABORTWARNING
!define MUI_ICON "hub-ia.ico"
!define MUI_UNICON "hub-ia.ico"
!define MUI_WELCOMEPAGE_TEXT "Hub-IA fait tourner des modèles d'IA sur ce PC.$\r$\n$\r$\nVos modèles, conversations et réglages déjà présents sont gardés.$\r$\n$\r$\nCliquez sur Suivant pour continuer."
!define MUI_DIRECTORYPAGE_TEXT_TOP "Vos modèles iront dans votre dossier personnel, sous « hub-ia\models ». Pour les mettre sur un autre disque, installez-y Hub-IA : ils iront alors dans son dossier « models ». Les modèles déjà rangés ailleurs sur ce PC seront trouvés et utilisés sur place."
!define MUI_FINISHPAGE_RUN
!define MUI_FINISHPAGE_RUN_TEXT "Ouvrir Hub-IA"
!define MUI_FINISHPAGE_RUN_FUNCTION Launch
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_COMPONENTS
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "French"

; Ferme Hub-IA proprement, puis attend que son fichier soit libre. Une version trop
; ancienne pour se fermer sur demande est laissée à la personne.
!macro CloseApp un
Function ${un}CloseApp
  IfFileExists "$INSTDIR\hub-ia.exe" 0 done
  nsExec::Exec '"$INSTDIR\hub-ia.exe" stop'
  Pop $0
  again:
  StrCpy $1 0
  ${Do}
    ClearErrors
    FileOpen $0 "$INSTDIR\hub-ia.exe" a
    ${IfNot} ${Errors}
      FileClose $0
      Goto done
    ${EndIf}
    Sleep 500
    IntOp $1 $1 + 1
  ${LoopUntil} $1 > 20
  MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "Hub-IA est encore ouvert. Quittez-le par son icône, près de l'horloge, ou fermez sa fenêtre noire, puis cliquez sur Réessayer." /SD IDCANCEL IDRETRY again
  SetErrorLevel 2
  Abort
  done:
FunctionEnd
!macroend
!insertmacro CloseApp ""
!insertmacro CloseApp "un."

Function .onInit
  ${IfNot} ${RunningX64}
    MessageBox MB_ICONSTOP "Hub-IA demande un Windows 64 bits." /SD IDOK
    Abort
  ${EndIf}
FunctionEnd

Function Launch
  SetOutPath "$INSTDIR"
  Exec '"$INSTDIR\hub-ia.exe" -open'
FunctionEnd

Section "Hub-IA" Main
  SectionIn RO
  Call CloseApp
  SetOutPath "$INSTDIR"
  File "${ROOT}/hub-ia.exe"
  File "${ROOT}/README.md"
  File "hub-ia.ico"
  File "${ROOT}/hub-ia.exemple.json"
  SetOutPath "$INSTDIR\engines"
  File /r "${ROOT}/engines/*"
  SetOutPath "$INSTDIR"
  ; Aucune console : la page s'ouvre dans le navigateur, une icône reste près de l'horloge.
  CreateShortcut "$SMPROGRAMS\Hub-IA.lnk" "$INSTDIR\hub-ia.exe" "-open" "$INSTDIR\hub-ia.ico" 0 SW_SHOWNORMAL "" "Modèles d'IA sur ce PC"
  WriteUninstaller "$INSTDIR\desinstaller.exe"
  WriteRegStr HKCU "${KEY}" "DisplayName" "Hub-IA"
  WriteRegStr HKCU "${KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${KEY}" "Publisher" "Hub-IA"
  WriteRegStr HKCU "${KEY}" "DisplayIcon" "$INSTDIR\hub-ia.ico"
  WriteRegStr HKCU "${KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${KEY}" "UninstallString" '"$INSTDIR\desinstaller.exe"'
  WriteRegStr HKCU "${KEY}" "QuietUninstallString" '"$INSTDIR\desinstaller.exe" /S'
  WriteRegDWORD HKCU "${KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${KEY}" "NoRepair" 1
  SectionGetSize ${Main} $0
  WriteRegDWORD HKCU "${KEY}" "EstimatedSize" $0
SectionEnd

Section "Icône sur le Bureau" Desktop
  CreateShortcut "$DESKTOP\Hub-IA.lnk" "$INSTDIR\hub-ia.exe" "-open" "$INSTDIR\hub-ia.ico" 0 SW_SHOWNORMAL
SectionEnd

Section /o "Démarrer avec Windows" Startup
  CreateShortcut "$SMSTARTUP\Hub-IA.lnk" "$INSTDIR\hub-ia.exe" "serve" "$INSTDIR\hub-ia.ico" 0 SW_SHOWNORMAL
SectionEnd

!insertmacro MUI_FUNCTION_DESCRIPTION_BEGIN
  !insertmacro MUI_DESCRIPTION_TEXT ${Main} "Le programme et ses moteurs."
  !insertmacro MUI_DESCRIPTION_TEXT ${Desktop} "Un raccourci sur le Bureau."
  !insertmacro MUI_DESCRIPTION_TEXT ${Startup} "Hub-IA se lance sans rien afficher à l'ouverture de session. Son icône est près de l'horloge."
!insertmacro MUI_FUNCTION_DESCRIPTION_END

; Seuls les fichiers posés par Hub-IA sont effacés : jamais le dossier d'installation entier,
; qui peut contenir autre chose. Les modèles restent toujours.
Section "un.Hub-IA" UnMain
  SectionIn RO
  Call un.CloseApp
  Delete "$SMPROGRAMS\Hub-IA.lnk"
  Delete "$DESKTOP\Hub-IA.lnk"
  Delete "$SMSTARTUP\Hub-IA.lnk"
  Delete "$INSTDIR\hub-ia.exe"
  Delete "$INSTDIR\hub-ia.exe.old"
  Delete "$INSTDIR\hub-ia.exe.new"
  Delete "$INSTDIR\hub-ia.exe.bad"
  Delete "$INSTDIR\README.md"
  Delete "$INSTDIR\hub-ia.ico"
  Delete "$INSTDIR\hub-ia.exemple.json"
  RMDir /r "$INSTDIR\engines"
  Delete "$INSTDIR\desinstaller.exe"
  DeleteRegKey HKCU "${KEY}"
SectionEnd

Section /o "un.Conversations et réglages" UnData
  RMDir /r "$PROFILE\hub-ia\data"
  RMDir "$PROFILE\hub-ia"
  Delete "$INSTDIR\hub-ia.json"
SectionEnd

; Un dossier de modèles n'est retiré que s'il ne contient aucun modèle.
Function un.CleanModels
  Pop $3
  IfFileExists "$3\*.*" 0 done
  StrCpy $1 0
  FindFirst $0 $2 "$3\*.*"
  ${DoWhile} $2 != ""
    ${If} $2 != "."
    ${AndIf} $2 != ".."
    ${AndIf} $2 != "Déposez vos modèles ici.txt"
      StrCpy $1 1
    ${EndIf}
    FindNext $0 $2
  ${Loop}
  FindClose $0
  ${If} $1 = 0
    Delete "$3\Déposez vos modèles ici.txt"
    RMDir "$3"
  ${Else}
    MessageBox MB_ICONINFORMATION "Vos modèles sont gardés dans :$\r$\n$3$\r$\n$\r$\nSupprimez ce dossier vous-même si vous n'en voulez plus." /SD IDOK
  ${EndIf}
  done:
FunctionEnd

Section "-un.Fin"
  SetOutPath "$TEMP"
  Push "$INSTDIR\models"
  Call un.CleanModels
  Push "$PROFILE\hub-ia\models"
  Call un.CleanModels
  RMDir "$PROFILE\hub-ia"
  RMDir "$INSTDIR"
SectionEnd

!insertmacro MUI_UNFUNCTION_DESCRIPTION_BEGIN
  !insertmacro MUI_DESCRIPTION_TEXT ${UnMain} "Le programme et ses moteurs. Vos modèles restent."
  !insertmacro MUI_DESCRIPTION_TEXT ${UnData} "Efface aussi vos conversations, préférences et base de connaissances. Irréversible."
!insertmacro MUI_UNFUNCTION_DESCRIPTION_END
