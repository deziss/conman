<#
.SYNOPSIS
    Applies licencia/conman-features.json and licencia/conman-plans.json to a
    Licencia deployment, idempotently.

.DESCRIPTION
    The Licencia app has no bulk importer for these payloads, so this script is
    how the ConMan feature catalogue and the community/pro/enterprise plans get
    (re)applied after a feature code changes.

      1. POST /api/v1/products/{productId}/features   for each missing feature key
      2. POST /api/v1/plans                            for each missing plan slug
      3. PUT  /api/v1/plans/{id}/entitlements          the whole matrix, every run

    Step 3 always rewrites, so editing a value in conman-plans.json and re-running
    is the whole update procedure. Existing plans are never deleted and never
    un-entitled implicitly: the payload is the complete matrix.

    Plans are left in whatever published state they have. Publishing a plan puts
    it in the storefront, which is a commercial decision, so this script does not
    make it. Pass -Publish if you mean to.

    The licence API key needs the same scope the licensing server uses; see
    LICENCIA_API_KEY in docs/CONFIGURATION.md.

.EXAMPLE
    $env:LICENCIA_API_KEY = '<your licence API key>'
    .\apply-licencia-catalogue.ps1

.EXAMPLE
    .\apply-licencia-catalogue.ps1 -BaseUrl https://licencia.deziss.com -Publish
#>
[CmdletBinding()]
param(
    [string]$BaseUrl = 'https://licencia.deziss.com',
    [string]$ApiKey  = $env:LICENCIA_API_KEY,
    [switch]$Publish
)

$ErrorActionPreference = 'Stop'

if ([string]::IsNullOrWhiteSpace($ApiKey)) {
    throw 'Set LICENCIA_API_KEY (or pass -ApiKey). It is deliberately not read from a file.'
}

$root     = Split-Path -Parent $MyInvocation.MyCommand.Path
$api      = $BaseUrl.TrimEnd('/') + '/api/v1'
$headers  = @{ 'x-api-key' = $ApiKey }
$jsonHdr  = @{ 'x-api-key' = $ApiKey; 'Content-Type' = 'application/json' }

function Invoke-JsonBody($Method, $Uri, $Value) {
    $json = ConvertTo-Json -InputObject $Value -Compress -Depth 8
    # Bytes, not a string: PowerShell's default encoding mangles non-ASCII in
    # plan descriptions.
    $bytes = [System.Text.Encoding]::UTF8.GetBytes($json)
    Invoke-RestMethod -Method $Method -Uri $Uri -Headers $jsonHdr -Body $bytes
}

$featureDoc = Get-Content (Join-Path $root 'conman-features.json') -Raw | ConvertFrom-Json
$planDoc    = Get-Content (Join-Path $root 'conman-plans.json')    -Raw | ConvertFrom-Json
$productId  = $featureDoc.product.id
if (-not $productId) { throw 'conman-features.json is missing product.id' }

# --- features ---------------------------------------------------------------
$features = Invoke-RestMethod -Uri "$api/products/$productId/features" -Headers $headers
foreach ($f in $featureDoc.features) {
    if ($features.key -contains $f.key) { continue }
    $body = @{ key = $f.key; name = $f.name; type = $f.type }
    if ($f.description) { $body.description = $f.description }
    if ($f.unitLabel)   { $body.unitLabel   = $f.unitLabel }
    # NONE is the column default and the DTO rejects nothing, but sending only
    # what is non-default keeps the payload portable across Licencia versions.
    if ($f.resetCycle -and $f.resetCycle -ne 'NONE') { $body.resetCycle = $f.resetCycle }
    Invoke-JsonBody Post "$api/products/$productId/features" $body | Out-Null
    Write-Output "feature created: $($f.key)"
}

# Re-read: the plan step resolves feature ids by key.
$features = Invoke-RestMethod -Uri "$api/products/$productId/features" -Headers $headers
$fmap = @{}
foreach ($f in $features) { $fmap[$f.key] = $f.id }

# --- plans ------------------------------------------------------------------
$existing = Invoke-RestMethod -Uri "$api/plans" -Headers $headers
$bySlug = @{}
foreach ($p in $existing.data) { $bySlug[$p.slug] = $p }

foreach ($p in $planDoc.plans) {
    $plan = $bySlug[$p.slug]
    if (-not $plan) {
        $plan = Invoke-JsonBody Post "$api/plans" @{
            productId    = $productId
            name         = $p.name
            slug         = $p.slug
            description  = $p.description
            billingCycle = $p.billingCycle
            currency     = $p.currency
            basePrice    = [double]$p.basePrice
            trialDays    = [int]$p.trialDays
            # Unpublished by default: see the .DESCRIPTION note on publishing.
            isPublic     = [bool]$Publish
        }
        Write-Output "plan created: $($p.slug)"
    } elseif ($Publish -and -not $plan.isPublic) {
        Invoke-JsonBody Patch "$api/plans/$($plan.id)" @{ isPublic = $true } | Out-Null
        Write-Output "plan published: $($p.slug)"
    }

    # Licencia's bulk endpoint replaces the set, so build it completely from the
    # payload. A feature the payload no longer mentions is dropped on purpose.
    $ents  = @()
    $codes = @{}
    foreach ($prop in $p.entitlements.features.PSObject.Properties) {
        if (-not $fmap.ContainsKey($prop.Name)) { Write-Warning "unknown feature key $($prop.Name)"; continue }
        $ents += @{ featureId = $fmap[$prop.Name]; booleanValue = [bool]$prop.Value }
        $codes[$prop.Name] = $true
    }
    foreach ($prop in $p.entitlements.limits.PSObject.Properties) {
        if (-not $fmap.ContainsKey($prop.Name)) { Write-Warning "unknown limit key $($prop.Name)"; continue }
        $ents += @{ featureId = $fmap[$prop.Name]; limitValue = [int]$prop.Value }
        $codes[$prop.Name] = $true
    }
    $soft = @($p.entitlements.softLimits)
    foreach ($prop in $p.entitlements.metered.PSObject.Properties) {
        if (-not $fmap.ContainsKey($prop.Name)) { Write-Warning "unknown metered key $($prop.Name)"; continue }
        $ents += @{
            featureId   = $fmap[$prop.Name]
            meteredFree = [int]$prop.Value
            softLimit   = [bool]($soft -contains $prop.Name)
        }
        $codes[$prop.Name] = $true
    }
    # A limit the payload omits entirely means "unlimited" to ConMan, so it is
    # correct to send no row for it. Do not synthesise -1 rows here.

    # @() so a single-element plan still serialises as an array, which is what
    # the PUT endpoint binds.
    Invoke-JsonBody Put "$api/plans/$($plan.id)/entitlements" @($ents) | Out-Null
    Write-Output "entitlements applied: $($p.slug) ($($ents.Count) rows)"
}

Write-Output ''
Write-Output "done. product=$productId base=$BaseUrl"
