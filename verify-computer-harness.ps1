param([string]$StateFile = "", [string]$CoordsFile = "")

Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing

$script:clicked = "0"
$script:text = ""
$script:form = $null
$script:btn = $null
$script:tb = $null

function Write-State {
    if ($StateFile -eq "") { return }
    $lines = @("clicked=$($script:clicked)", "text=$($script:text)", "title=$($script:form.Text)")
    [System.IO.File]::WriteAllLines($StateFile, $lines, (New-Object System.Text.UTF8Encoding($false)))
}

function Write-Coords {
    if ($CoordsFile -eq "") { return }
    $p1 = $script:btn.PointToScreen([System.Drawing.Point]::new(0, 0))
    $p2 = $script:tb.PointToScreen([System.Drawing.Point]::new(0, 0))
    $lines = @(
        "btn=$($p1.X),$($p1.Y),$($script:btn.Width),$($script:btn.Height)",
        "tb=$($p2.X),$($p2.Y),$($script:tb.Width),$($script:tb.Height)",
        "win=$($script:form.Left),$($script:form.Top)"
    )
    [System.IO.File]::WriteAllLines($CoordsFile, $lines, (New-Object System.Text.UTF8Encoding($false)))
}

$script:form = New-Object System.Windows.Forms.Form
$script:form.Text = "talon-harness"
$script:form.StartPosition = "Manual"
$script:form.Location = New-Object System.Drawing.Point(240, 200)
$script:form.Size = New-Object System.Drawing.Size(560, 380)
$script:form.TopMost = $true

$script:btn = New-Object System.Windows.Forms.Button
$script:btn.Name = "btnClick"
$script:btn.Text = "ClickMe"
$script:btn.Location = New-Object System.Drawing.Point(30, 30)
$script:btn.Size = New-Object System.Drawing.Size(170, 55)
$script:btn.Add_Click({
    $script:clicked = "1"
    $script:form.Text = "clicked-ok"
    Write-State
})

$script:tb = New-Object System.Windows.Forms.TextBox
$script:tb.Name = "txtInput"
$script:tb.Location = New-Object System.Drawing.Point(30, 120)
$script:tb.Size = New-Object System.Drawing.Size(460, 30)
$script:tb.Add_TextChanged({
    $script:text = $script:tb.Text
    Write-State
})

$script:form.Controls.Add($script:btn)
$script:form.Controls.Add($script:tb)
$script:form.Add_Shown({
    $script:form.Activate()
    Write-Coords
    Write-State
})

[System.Windows.Forms.Application]::Run($script:form)
