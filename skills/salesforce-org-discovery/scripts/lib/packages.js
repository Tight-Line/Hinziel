// Packages the inventory knows by name: what each puts into an org that a
// retrieve brings down as if the org had built it (unmanaged templates, pages,
// actions, permission sets), and any records it keeps in custom metadata that
// are worth spelling out. Without an entry, a package's components without a
// namespace count as the org's own.
//
// To teach the inventory a package, add an entry. Every field but id and name
// is optional:
//
//   id           short key; becomes the components' origin and the ref rollups:<id>
//   name         how the catalogue names it
//   apps         app API names it installs
//   pages        Lightning pages (FlexiPage names) it installs
//   actions      quick actions it installs (names, Object.Name)
//   permsets     permission sets it installs
//   layouts      page layouts it installs (Object-Layout Name)
//   rollups      custom metadata records holding rollups it computes:
//                { type, label, fields: { summaryObject, summaryField,
//                  detailObject, detailField, amountField, operation, active, filterGroup } }
'use strict';

const KNOWN_PACKAGES = [
  {
    id: 'npsp',
    name: 'NPSP',
    apps: /^Nonprofit_Success_Pack$/,
    pages: /^NPSP_/,
    actions: /(Donation|Gift|Grant|Membership|InKind|Recurring_Donation|Deliverable|New_Household_Account|New_Organization)$/,
    permsets: /^(Edit_Donations|Edit_Donations_and_Payments|View_Donations|Gift_Entry_Recommended|NPSP_Data_Import)$/,
    layouts: /^(Account-(Household|Organization) Lightning Layout|Contact-Contact Lightning Layout|npe\d*__|npsp__)/,
    rollups: {
      type: 'npsp__Rollup',
      label: 'NPSP customizable rollups',
      fields: {
        summaryObject: 'npsp__Summary_Object__c', summaryField: 'npsp__Summary_Field__c',
        detailObject: 'npsp__Detail_Object__c', detailField: 'npsp__Detail_Field__c', amountField: 'npsp__Amount_Field__c',
        operation: 'npsp__Operation__c', active: 'npsp__Active__c', filterGroup: 'npsp__Filter_Group__c',
      },
    },
  },
];

// The id of the known package that installed a component of this kind, or undefined.
function packageOf(kind, name) {
  const p = KNOWN_PACKAGES.find(k => k[kind] && k[kind].test(name));
  return p ? p.id : undefined;
}

const packageName = id => (KNOWN_PACKAGES.find(k => k.id === id) || { name: id }).name;

module.exports = { KNOWN_PACKAGES, packageOf, packageName };
