param([int]$Right = 3, [string]$Shot = "")
Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
Add-Type -MemberDefinition '[DllImport("user32.dll")] public static extern void keybd_event(byte bVk, byte bScan, uint dwFlags, int dwExtraInfo);' -Name K -Namespace W
function Tap([byte]$vk) {
  [W.K]::keybd_event($vk, 0, 0, 0)
  [W.K]::keybd_event($vk, 0, 2, 0)
  Start-Sleep -Milliseconds 150
}
# Win+B focuses the notification area
[W.K]::keybd_event(0x5B, 0, 0, 0)
Tap 0x42
[W.K]::keybd_event(0x5B, 0, 2, 0)
Start-Sleep -Milliseconds 600
for ($i = 0; $i -lt $Right; $i++) { Tap 0x27 }
Tap 0x5D   # context-menu key
Start-Sleep -Milliseconds 1200
if ($Shot -ne "") {
  $b = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
  $bmp = New-Object System.Drawing.Bitmap $b.Width, $b.Height
  $g = [System.Drawing.Graphics]::FromImage($bmp)
  $g.CopyFromScreen($b.Location, [System.Drawing.Point]::Empty, $b.Size)
  $bmp.Save($Shot, [System.Drawing.Imaging.ImageFormat]::Png)
  $g.Dispose(); $bmp.Dispose()
  Write-Output ("saved " + $Shot)
} else { Write-Output "done" }
