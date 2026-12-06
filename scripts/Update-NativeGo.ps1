param([Parameter(Mandatory)][string]$Executable,[ValidatePattern('^[a-z0-9-]+$')][string]$EvidencePrefix=('update-' + (Get-Date -Format 'yyyyMMdd-HHmmss-fff')),[switch]$Restart)
$ErrorActionPreference='Stop'
. "$PSScriptRoot/NativeControl.ps1"
$projectRoot=Split-Path $PSScriptRoot -Parent
$evidence=Join-Path $projectRoot 'build/diagnostics'
function Assert-EvidenceDirectory {
    $path=[IO.Path]::GetFullPath($evidence)
    if($path -ne [IO.Path]::GetFullPath((Join-Path $projectRoot 'build/diagnostics'))){throw "Unexpected diagnostics path: $path"}
    # A junction anywhere above diagnostics could redirect evidence outside the project.
    for($dir=[IO.DirectoryInfo]::new($path);$dir;$dir=$dir.Parent){
        $item=Get-Item -LiteralPath $dir.FullName -Force -ErrorAction Ignore
        if($item -and (-not $item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint))){
            throw "Refused linked or non-directory evidence path: $($dir.FullName)"
        }
    }
}
Assert-EvidenceDirectory
New-Item -ItemType Directory -Path $evidence -Force | Out-Null
function Write-DeploymentEvidence {
    param([ValidateSet('before','update','retention')][string]$Kind,[string]$Json)
    Assert-EvidenceDirectory
    $path=Join-Path $evidence "$EvidencePrefix-$Kind.json"
    $item=Get-Item -LiteralPath $path -Force -ErrorAction Ignore
    if($item -and ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint))){throw "Refused linked or non-file evidence: $path"}
    Set-Content -LiteralPath $path -Value $Json
}
function Sync-StartMenu {
    $appData=[Environment]::GetFolderPath('ApplicationData')
    if(-not $appData){throw 'ApplicationData is unavailable'}
    $pinned=Join-Path $appData 'Microsoft/Internet Explorer/Quick Launch/User Pinned/StartMenu'
    $programs=Join-Path $appData 'Microsoft/Windows/Start Menu/Programs'
    New-Item -ItemType Directory -Path $pinned -Force | Out-Null
    $shell=New-Object -ComObject WScript.Shell
    foreach($directory in $pinned,$programs){
        $path=Join-Path $directory 'MyScreen.lnk'
        if($directory -eq $pinned -or (Test-Path -LiteralPath $path -PathType Leaf)){
            $shortcut=$shell.CreateShortcut($path)
            $shortcut.TargetPath=$Executable
            $shortcut.Arguments=''
            $shortcut.WorkingDirectory=Split-Path -LiteralPath $Executable
            $shortcut.IconLocation="$Executable,0"
            $shortcut.Save()
        }
    }
    Add-Type -AssemblyName Microsoft.VisualBasic
    foreach($directory in $pinned,$programs){
        $legacyPin=Join-Path $directory 'MonitorsFocus.lnk'
        if(Test-Path -LiteralPath $legacyPin -PathType Leaf){
            [Microsoft.VisualBasic.FileIO.FileSystem]::DeleteFile($legacyPin,'OnlyErrorDialogs','SendToRecycleBin')
        }
    }
    if(-not ('MyScreen.DeploymentShell' -as [type])){
        Add-Type -Namespace MyScreen -Name DeploymentShell -MemberDefinition @'
[System.Runtime.InteropServices.DllImport("shell32.dll")]
public static extern void SHChangeNotify(uint eventId, uint flags, System.IntPtr item1, System.IntPtr item2);
'@
    }
    [MyScreen.DeploymentShell]::SHChangeNotify(0x08000000,0x0000,[IntPtr]::Zero,[IntPtr]::Zero)
}
function Remove-OldDeploymentEvidence {
    Assert-EvidenceDirectory
    $directory=(Get-Item -LiteralPath $evidence -Force).FullName
    # Only deployment triplets are eligible; leave unrelated logs and subdirectories alone.
    $groups=Get-ChildItem -LiteralPath $directory -File -Force | ForEach-Object {
        if($_.Name -match '^(?<Prefix>[a-z0-9-]+)-(?:before|update|retention)\.json$'){
            [pscustomobject]@{Prefix=$Matches.Prefix;File=$_}
        }
    } | Group-Object Prefix | Sort-Object @{Expression={($_.Group.File.LastWriteTimeUtc | Measure-Object -Maximum).Maximum};Descending=$true},Name
    $obsolete=@($groups | Select-Object -Skip 5 | ForEach-Object {$_.Group.File})
    if(-not $obsolete.Count){return}
    foreach($file in $obsolete){
        $item=Get-Item -LiteralPath $file.FullName -Force
        if($item.DirectoryName -ne $directory -or $item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)){
            throw "Refused out-of-scope or linked evidence: $($file.FullName)"
        }
    }
    Add-Type -AssemblyName Microsoft.VisualBasic
    foreach($file in $obsolete){
        [Microsoft.VisualBasic.FileIO.FileSystem]::DeleteFile($file.FullName,'OnlyErrorDialogs','SendToRecycleBin')
    }
}
$Executable=(Resolve-Path -LiteralPath $Executable).Path
if([IO.Path]::GetFileName($Executable) -ne 'MyScreen.exe'){throw 'Use a product build'}
$owners=@(Get-CimInstance Win32_Process -Filter "Name='MyScreen.exe' OR Name='MonitorsFocus.Go.exe'")
if($owners.Count -ne 1 -or @(Get-Process MonitorsFocus -ErrorAction SilentlyContinue).Count){throw 'Need one exclusive Go core'}
$oldPath=$owners[0].ExecutablePath
$legacy=$owners[0].Name -eq 'MonitorsFocus.Go.exe'
if($oldPath -eq $Executable -and -not $Restart){throw 'Use a new immutable package path or explicit -Restart'}
$before=Send-Go -Legacy:$legacy
if($before.Displays.Count -lt 1 -or @($before.Displays|Where-Object Error).Count){throw 'Hardware state needs attention'}
$wasScheduled=$before.Settings.ScheduleEnabled -and ([string]$before.Source).StartsWith('时间计划')
Write-DeploymentEvidence before ($before|ConvertTo-Json -Depth 40)
$oldProcess=Get-Process -Id $owners[0].ProcessId
$wasOpen=$oldProcess.MainWindowHandle -ne 0
$newProcess=$null;$updated=$false;$exited=$false
function Restore-Latest {
    param([switch]$Old)
    $s=Send-Go -Legacy:$Old
    if($s.FocusPaused -ne $before.FocusPaused){$s=Send-Go @{Action='pause'} -Legacy:$Old}
    # A running transition has non-rounded targets. Let the plan continue instead
    # of rounding its temperature through manual controls and putting it on hold.
    if($wasScheduled){$null=Send-Go @{Action='resume-plan'} -Legacy:$Old;return}
    $source=$before.Settings.BrightnessLinkCalibration.SourceId
    $displays=if($before.Settings.Linked -and $source){@($before.Displays|Where-Object Id -eq $source)}else{@($before.Displays)}
    foreach($d in $displays){$null=Send-Go @{Action='brightness';Id=$d.Id;Value=$d.Brightness} -Legacy:$Old}
    foreach($d in $before.Displays){$r=@{Action=if($null -eq $d.Kelvin){'restore-color'}else{'temperature'};Id=$d.Id};if($null -ne $d.Kelvin){$r.Value=$d.Kelvin};$null=Send-Go $r -Legacy:$Old}
}
function Wait-Hardware {
    param([switch]$Old)
    $deadline=[DateTime]::UtcNow.AddSeconds(20)
    do{Start-Sleep -Milliseconds 200;try{$s=Send-Go -Legacy:$Old}catch{$s=$null}}while((-not $s -or $s.Displays.Count -ne $before.Displays.Count) -and [DateTime]::UtcNow -lt $deadline)
    if(-not $s -or $s.Displays.Count -ne $before.Displays.Count){throw 'Core hardware not ready'}
}
try {
    $null=Send-Go @{Action='host-exit'} -Legacy:$legacy
    if(-not $oldProcess.WaitForExit(20000)){throw 'Previous core did not exit normally'}
    $exited=$true
    $newProcess=Start-Process $Executable -ArgumentList '--mode native --hardware --production --background' -PassThru -WindowStyle Hidden
    Wait-Hardware;Restore-Latest
    $now=Send-Go
    $matches=$true;foreach($d in $before.Displays){$n=@($now.Displays|Where-Object Id -eq $d.Id);if($n.Count -ne 1 -or $n[0].Error -or (-not $wasScheduled -and ($n[0].Brightness -ne $d.Brightness -or $n[0].Kelvin -ne $d.Kelvin))){$matches=$false}}
    if($wasScheduled -and ((-not ([string]$now.Source).StartsWith('时间计划')) -or $now.Settings.Revision -ne $before.Settings.Revision)){$matches=$false}
    $run=Get-ItemProperty 'HKCU:/Software/Microsoft/Windows/CurrentVersion/Run'
    $startup=$run.MyScreen
    $expected='"'+$Executable+'" --mode native --hardware --production --background'
    if(-not $before.Settings.LaunchOnStartup){$expected=$null}
    if(-not $matches -or $now.FocusPaused -ne $before.FocusPaused -or $now.Error -or $now.Warning -or $startup -ne $expected -or $run.MonitorsFocus -or $run.'MonitorsFocus.ControlCenter'){throw 'Updated core final state mismatch'}
    if($wasOpen){$null=Send-Go @{Action='host-open'}}
    $updated=$true
    $startMenuUpdated=$false
    try{Sync-StartMenu;$startMenuUpdated=$true}
    catch{Write-Warning "Start11 shortcut sync failed: $_" -WarningAction Continue}
    Write-DeploymentEvidence update (@{At=(Get-Date).ToString('o');Updated=$true;StartMenuUpdated=$startMenuUpdated;Executable=$Executable;PreviousExecutable=$oldPath;Pid=$newProcess.Id;TargetsPreserved=($matches -and -not $wasScheduled);PlanResumed=[bool]$wasScheduled;FocusPreserved=$true;Startup=$startup;Error=$now.Error;Warning=$now.Warning}|ConvertTo-Json)
}finally {
    if(-not $updated -and $exited){
        if($newProcess){$newProcess.Refresh();if(-not $newProcess.HasExited){$null=Send-Go @{Action='host-exit'};if(-not $newProcess.WaitForExit(20000)){throw 'Cannot drain new core; refused concurrent rollback'}}}
        $null=Start-Process $oldPath -ArgumentList '--mode native --hardware --production --background' -PassThru -WindowStyle Hidden
        Wait-Hardware -Old:$legacy;Restore-Latest -Old:$legacy
        if($legacy){
            # An older binary can only register its own name. Retire the new one
            # after the rollback core has initialized successfully.
            foreach($key in 'HKCU:/Software/Microsoft/Windows/CurrentVersion/Run','HKCU:/Software/Microsoft/Windows/CurrentVersion/Explorer/StartupApproved/Run'){
                Remove-ItemProperty -LiteralPath $key -Name MyScreen -ErrorAction SilentlyContinue
            }
        }
        if($wasOpen){$null=Send-Go @{Action='host-open'} -Legacy:$legacy}
    }
}
if($updated){
    try{
        Write-DeploymentEvidence retention (& "$PSScriptRoot/Remove-OldPackages.ps1" | ConvertTo-Json -Depth 4)
    }finally{
        try{Remove-OldDeploymentEvidence}
        catch{Write-Warning "Deployment evidence retention failed: $_" -WarningAction Continue}
    }
}
