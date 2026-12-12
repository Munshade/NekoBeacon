param(
    [Parameter(Mandatory = $true)]
    [string]$SourceImage
)

$ErrorActionPreference = "Stop"
Add-Type -AssemblyName System.Drawing

$root = Split-Path -Parent $PSScriptRoot
$srcFull = (Resolve-Path $SourceImage).Path
$masterBmp = [System.Drawing.Bitmap]::FromFile($srcFull)

function New-RoundedRectPath([float]$x, [float]$y, [float]$w, [float]$h, [float]$r) {
    $path = New-Object System.Drawing.Drawing2D.GraphicsPath
    $d = $r * 2
    $path.AddArc($x, $y, $d, $d, 180, 90)
    $path.AddArc($x + $w - $d, $y, $d, $d, 270, 90)
    $path.AddArc($x + $w - $d, $y + $h - $d, $d, $d, 0, 90)
    $path.AddArc($x, $y + $h - $d, $d, $d, 90, 90)
    $path.CloseFigure()
    return $path
}

function Export-IconPng(
    [System.Drawing.Bitmap]$src,
    [int]$size,
    [string]$outPath,
    [ValidateSet("square", "rounded", "circle")]
    [string]$mask = "rounded",
    [float]$cropMarginFrac = 0.0
) {
    $dir = Split-Path -Parent $outPath
    if (-not (Test-Path $dir)) { New-Item -ItemType Directory -Path $dir -Force | Out-Null }

    $bmp = New-Object System.Drawing.Bitmap($size, $size, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
    $g = [System.Drawing.Graphics]::FromImage($bmp)
    $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::HighQuality
    $g.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
    $g.PixelOffsetMode = [System.Drawing.Drawing2D.PixelOffsetMode]::HighQuality
    $g.CompositingQuality = [System.Drawing.Drawing2D.CompositingQuality]::HighQuality
    $g.Clear([System.Drawing.Color]::Transparent)

    if ($mask -eq "rounded") {
        $radius = [math]::Max(2.0, $size * 0.22)
        $clip = New-RoundedRectPath 0 0 $size $size $radius
        $g.SetClip($clip)
    } elseif ($mask -eq "circle") {
        $clip = New-Object System.Drawing.Drawing2D.GraphicsPath
        $clip.AddEllipse(0, 0, $size, $size)
        $g.SetClip($clip)
    }

    $marginX = [int][math]::Round($src.Width * $cropMarginFrac)
    $marginY = [int][math]::Round($src.Height * $cropMarginFrac)
    $srcRect = New-Object System.Drawing.Rectangle($marginX, $marginY, ($src.Width - 2 * $marginX), ($src.Height - 2 * $marginY))
    $dstRect = New-Object System.Drawing.Rectangle(0, 0, $size, $size)

    $attrs = New-Object System.Drawing.Imaging.ImageAttributes
    $attrs.SetWrapMode([System.Drawing.Drawing2D.WrapMode]::TileFlipXY)
    $g.DrawImage($src, $dstRect, $srcRect.X, $srcRect.Y, $srcRect.Width, $srcRect.Height, [System.Drawing.GraphicsUnit]::Pixel, $attrs)

    $attrs.Dispose()
    $g.Dispose()
    $bmp.Save($outPath, [System.Drawing.Imaging.ImageFormat]::Png)
    $bmp.Dispose()
}

function Write-MultiResIco([string[]]$pngPaths, [int[]]$sizes, [string]$icoOutPath) {
    $frames = @()
    for ($i = 0; $i -lt $pngPaths.Length; $i++) {
        $frames += ,@($sizes[$i], [System.IO.File]::ReadAllBytes($pngPaths[$i]))
    }
    $ms = New-Object System.IO.MemoryStream
    $bw = New-Object System.IO.BinaryWriter($ms)
    # ICONDIR header
    $bw.Write([uint16]0)
    $bw.Write([uint16]1)
    $bw.Write([uint16]$frames.Length)

    $offset = 6 + (16 * $frames.Length)
    foreach ($frame in $frames) {
        $sz = [int]$frame[0]
        $bytes = [byte[]]$frame[1]
        $dim = if ($sz -ge 256) { [byte]0 } else { [byte]$sz }
        $bw.Write($dim)          # width
        $bw.Write($dim)          # height
        $bw.Write([byte]0)       # color palette
        $bw.Write([byte]0)       # reserved
        $bw.Write([uint16]1)     # color planes
        $bw.Write([uint16]32)    # bpp
        $bw.Write([uint32]$bytes.Length)
        $bw.Write([uint32]$offset)
        $offset += $bytes.Length
    }
    foreach ($frame in $frames) {
        $bw.Write([byte[]]$frame[1])
    }
    $bw.Flush()
    $dir = Split-Path -Parent $icoOutPath
    if (-not (Test-Path $dir)) { New-Item -ItemType Directory -Path $dir -Force | Out-Null }
    [System.IO.File]::WriteAllBytes($icoOutPath, $ms.ToArray())
    $bw.Dispose()
    $ms.Dispose()
}

try {
    # 1. Master and hero store assets
    Export-IconPng $masterBmp 1024 (Join-Path $root "assets\nekobeacon-master.png") "square" 0.0
    Export-IconPng $masterBmp 512  (Join-Path $root "assets\nekobeacon-icon-512.png") "rounded" 0.04

    # 2. Browser extension icons (tight crop on 16px for toolbar legibility)
    Export-IconPng $masterBmp 16  (Join-Path $root "extension\icons\icon16.png") "rounded" 0.10
    Export-IconPng $masterBmp 48  (Join-Path $root "extension\icons\icon48.png") "rounded" 0.06
    Export-IconPng $masterBmp 128 (Join-Path $root "extension\icons\icon128.png") "rounded" 0.04

    # 3. Embedded Windows tray icon (32x32 crisp RGBA PNG decoded by Go tray_windows.go)
    Export-IconPng $masterBmp 32 (Join-Path $root "daemon\internal\tray\tray_icon_32.png") "rounded" 0.08

    # 4. Multi-resolution Windows .ico (16, 32, 48, 256) for installer & shortcuts
    $tmpDir = Join-Path $env:TEMP ("nekobeacon-ico-" + [guid]::NewGuid().ToString("N"))
    New-Item -ItemType Directory -Path $tmpDir -Force | Out-Null
    $icoSizes = @(16, 32, 48, 256)
    $icoPngs = @()
    foreach ($sz in $icoSizes) {
        $crop = if ($sz -le 32) { 0.08 } else { 0.04 }
        $p = Join-Path $tmpDir "ico_$sz.png"
        Export-IconPng $masterBmp $sz $p "rounded" $crop
        $icoPngs += $p
    }
    Write-MultiResIco $icoPngs $icoSizes (Join-Path $root "installer\nekobeacon.ico")
    Remove-Item -Recurse -Force $tmpDir

    # 5. Android launcher mipmaps (square rounded + circular)
    $mipmaps = @{
        "mipmap-mdpi"    = 48
        "mipmap-hdpi"    = 72
        "mipmap-xhdpi"   = 96
        "mipmap-xxhdpi"  = 144
        "mipmap-xxxhdpi" = 192
    }
    foreach ($entry in $mipmaps.GetEnumerator()) {
        $resDir = Join-Path $root ("android\app\src\main\res\" + $entry.Key)
        Export-IconPng $masterBmp $entry.Value (Join-Path $resDir "ic_launcher.png") "rounded" 0.04
        Export-IconPng $masterBmp $entry.Value (Join-Path $resDir "ic_launcher_round.png") "circle" 0.02
    }

    Write-Host "Exported all NekoBeacon icons successfully."
} finally {
    $masterBmp.Dispose()
}
