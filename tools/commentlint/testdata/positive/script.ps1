$url = "https://example.com/#frag # not a comment"
$raw = '# hash'
$block = @"
# inside here-string <# not a comment #>
"@
Write-Output ($url + $raw + $block)
