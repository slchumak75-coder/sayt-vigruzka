#ifndef AppVersion
  #define AppVersion "dev"
#endif

[Setup]
AppId={{6D8C0AC1-8AB6-4C1D-A83E-AB6B73D5E47D}
AppName=Конвертер выгрузки для сайта — ТД Комплект
AppVersion={#AppVersion}
AppPublisher=ТД Комплект
DefaultDirName={localappdata}\Programs\sayt-vigruzka
DefaultGroupName=Конвертер выгрузки для сайта
UninstallDisplayName=Конвертер выгрузки для сайта — ТД Комплект
UninstallDisplayIcon={app}\sayt-vigruzka.exe
PrivilegesRequired=lowest
ArchitecturesAllowed=x64
ArchitecturesInstallIn64BitMode=x64
WizardStyle=modern
SetupIconFile=..\assets\program-icon.ico
OutputDir=..\dist
OutputBaseFilename=sayt-vigruzka-{#AppVersion}-setup
Compression=lzma2
SolidCompression=yes
CloseApplications=yes
RestartApplications=no

[Tasks]
Name: "desktopicon"; Description: "Создать ярлык на рабочем столе"; GroupDescription: "Дополнительно:"; Flags: unchecked

[Files]
Source: "..\dist\payload\sayt-vigruzka.exe"; DestDir: "{app}"; DestName: "sayt-vigruzka.exe"; Flags: ignoreversion
Source: "..\assets\program-icon.ico"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{autoprograms}\Конвертер выгрузки для сайта"; Filename: "{app}\sayt-vigruzka.exe"; IconFilename: "{app}\program-icon.ico"
Name: "{autodesktop}\Конвертер выгрузки для сайта"; Filename: "{app}\sayt-vigruzka.exe"; IconFilename: "{app}\program-icon.ico"; Tasks: desktopicon

[Run]
Filename: "{app}\sayt-vigruzka.exe"; Description: "Запустить программу"; Flags: postinstall nowait skipifsilent
