# Test fixture

`force-app/` is a small org's metadata: the sfplay practice org (one custom
object with a flow, Apex, an LWC, pages, an app, a report and a DLRS rollup),
plus three NPSP components written by hand to exercise
`scripts/lib/packages.js`: the `NPSP_Template_Page` Lightning page, the
`Edit_Donations` permission set and the `npsp__Rollup.Total_Gifts` rollup.
It holds no client's metadata; keep it that way.
