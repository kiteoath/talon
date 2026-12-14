param([int]$X = 700, [int]$Y = 600, [int]$Ticks = -5, [string]$Shot = "")
Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
Add-Type -MemberDefinition '[DllImport("user32.dll")] public static extern void mouse_event(int f, int dx, int dy, int c, int e);' -Name U -Namespace W
[System.Windows.Forms.Cursor]::Position = New-Object System.Drawing.Point($X, $Y)
Start-Sleep -Milliseconds 200
for ($i = 0; $i -lt [Math]::Abs($Ticks); $i++) {
  $dir = if ($Ticks -lt 0) { 0x0800 } else { 0x0800 }
  [W.U]::mouse_event($dir, 0, 0, ($(if ($Ticks -lt 0) { -120 } else { 120 })), 0)
  Start-Sleep -Milliseconds 120
}
Start-Sleep -Milliseconds 700
if ($Shot -ne "") {
  $b = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
  $bmp = New-Object System.Drawing.Bitmap $b.Width, $b.Height
  $g = [System.Drawing.Graphics]::FromImage($bmp)
  $g.CopyFromScreen($b.Location, [System.Drawing.Point]::Empty, $b.Size)
  $bmp.Save($Shot, [System.Drawing.Imaging.ImageFormat]::Png)
  $g.Dispose(); $bmp.Dispose()
  Write-Output ("saved " + $Shot)
} else { Write-Output "scrolled" }
